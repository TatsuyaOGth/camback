package applog

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TatsuyaOGth/camback/internal/transport"
	"github.com/TatsuyaOGth/camback/internal/transport/fake"
)

func TestSanitizeHost(t *testing.T) {
	cases := map[string]string{
		"MacBook-Air.local":     "MacBook-Air",
		"desk.example.com":      "desk",
		"DESKTOP-AB12CD":        "DESKTOP-AB12CD",
		"my pc_2":               "my-pc_2",
		"ノートPC":                 "PC", // non-ASCII becomes "-", trimmed at the ends
		"":                      "unknown",
		"---":                   "unknown",
		strings.Repeat("a", 40): strings.Repeat("a", maxHostLen),
	}
	for in, want := range cases {
		if got := sanitizeHost(in); got != want {
			t.Errorf("sanitizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// openTemp opens a log in a temporary home.
func openTemp(t *testing.T) *Log {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LocalAppData", home)
	t.Setenv("XDG_STATE_HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	lg, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lg.Close() })
	return lg
}

func TestOpen(t *testing.T) {
	lg := openTemp(t)
	if !strings.Contains(lg.ID, "-"+lg.Host+"-") {
		t.Errorf("run id %q lacks the host name %q", lg.ID, lg.Host)
	}
	if filepath.Base(lg.Path) != "camback-"+lg.ID+".jsonl" {
		t.Errorf("file name %q does not match the run id %q", lg.Path, lg.ID)
	}
	lg.Info("start")
	if err := lg.Close(); err != nil {
		t.Fatal(err)
	}
	if err := lg.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	data, _ := os.ReadFile(lg.Path)
	if !strings.Contains(string(data), `"run":"`+lg.ID+`"`) {
		t.Errorf("record lacks the run id: %s", data)
	}
	want := transport.Path("/logs/" + lg.Start.Format("2006") + "/camback-" + lg.ID + ".jsonl")
	if got := lg.RemotePath("/logs"); got != want {
		t.Errorf("RemotePath = %s, want %s", got, want)
	}
}

func TestUpload(t *testing.T) {
	lg := openTemp(t)
	lg.Info("start")
	lg.Close()
	want, _ := os.ReadFile(lg.Path)

	nas := fake.New()
	nas.MkdirAll("/home")
	dest := lg.RemotePath("/home/camback/logs")
	if err := Upload(nas, lg.Path, dest, 0o640, 0o750); err != nil {
		t.Fatal(err)
	}
	if got, _ := nas.Get(dest); string(got) != string(want) {
		t.Errorf("%s = %q, want %q", dest, got, want)
	}
	if p := nas.Paths(); len(p) != 1 {
		t.Errorf("expected only the log, got %v", p)
	}
	if fi, _ := nas.Stat(dest); fi.Mode != 0o640 {
		t.Errorf("file mode 0o%o, want 0o640", fi.Mode)
	}
	for _, d := range []transport.Path{"/home/camback", "/home/camback/logs", dest.Dir()} {
		if fi, _ := nas.Stat(d); fi.Mode != 0o750 {
			t.Errorf("%s: mode 0o%o, want 0o750", d, fi.Mode)
		}
	}
	if fi, _ := nas.Stat("/home"); fi.Mode == 0o750 {
		t.Error("an existing folder's mode was changed")
	}

	// Never replaces a file.
	nas.Put(dest, []byte("other"), time.Now())
	err := Upload(nas, lg.Path, dest, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("upload onto an existing file: %v", err)
	}
	if got, _ := nas.Get(dest); string(got) != "other" {
		t.Errorf("existing file replaced: %q", got)
	}
	if p := nas.Paths(); len(p) != 1 {
		t.Errorf("temporary file left behind: %v", p)
	}
}

func TestUploadModeNotApplied(t *testing.T) {
	lg := openTemp(t)
	lg.Close()
	nas := fake.New()
	nas.IgnoreChmod = true
	err := Upload(nas, lg.Path, "/logs/x.jsonl", 0o640, 0)
	if err == nil || !strings.Contains(err.Error(), "does not apply permissions") {
		t.Fatalf("err = %v", err)
	}
	if _, serr := nas.Stat("/logs/x.jsonl"); !errors.Is(serr, fs.ErrNotExist) {
		t.Errorf("log saved although its mode was not applied")
	}
	if p := nas.Paths(); len(p) != 0 {
		t.Errorf("temporary file left behind: %v", p)
	}
}

func TestOutbox(t *testing.T) {
	lg := openTemp(t)
	lg.Info("start")
	lg.Close()
	box := Outbox{Dir: filepath.Join(t.TempDir(), "outbox")}
	list := func(remote string) []Pending {
		t.Helper()
		p, err := box.List(remote)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := list("nas"); len(p) != 0 { // no folder yet
		t.Fatalf("pending = %v", p)
	}
	for range 2 { // adding a log again does not duplicate it
		if err := box.Add(lg, "nas"); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(box.Dir, "damaged.json"), nil, 0o600)
	if p := list("other"); len(p) != 0 {
		t.Errorf("another remote's logs: %v", p)
	}
	p := list("nas")
	if len(p) != 1 || p[0].Local != lg.Path {
		t.Fatalf("pending = %v", p)
	}

	nas := fake.New()
	if err := box.Send(nas, p[0], "/logs", 0, 0); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(lg.Path)
	if got, _ := nas.Get(lg.RemotePath("/logs")); string(got) != string(want) {
		t.Errorf("sent %q, want %q", got, want)
	}
	if p := list("nas"); len(p) != 0 {
		t.Errorf("still pending after sending: %v", p)
	}

	// Already on the NAS: the earlier copy had finished after all.
	box.Add(lg, "nas")
	if err := box.Send(nas, list("nas")[0], "/logs", 0, 0); err != nil {
		t.Fatal(err)
	}
	if p := list("nas"); len(p) != 0 {
		t.Errorf("still pending although on the NAS: %v", p)
	}

	// Deleted from this PC: nothing left to send.
	box.Add(lg, "nas")
	os.Remove(lg.Path)
	if p := list("nas"); len(p) != 0 {
		t.Errorf("a deleted log is pending: %v", p)
	}
	if left, _ := os.ReadDir(box.Dir); len(left) != 0 {
		t.Errorf("entries left in the outbox: %v", left)
	}
}

// rivalNAS lets another upload of the same log start, and fail, right before
// the first one is renamed.
type rivalNAS struct {
	*fake.FS
	rival func()
}

func (r *rivalNAS) Rename(from, to transport.Path) error {
	r.rival()
	return r.FS.Rename(from, to)
}

type brokenWrites struct{ *fake.FS }

type brokenWriter struct{ io.WriteCloser }

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("connection lost") }

func (b brokenWrites) Create(p transport.Path) (io.WriteCloser, error) {
	w, err := b.FS.Create(p)
	return brokenWriter{w}, err
}

// Two runs can send the same pending log at once: neither may touch the
// other's temporary file.
func TestUploadConcurrent(t *testing.T) {
	lg := openTemp(t)
	lg.Info("start")
	lg.Close()
	want, _ := os.ReadFile(lg.Path)
	nas := fake.New()
	dest := lg.RemotePath("/logs")
	r := &rivalNAS{FS: nas, rival: func() {
		if err := Upload(brokenWrites{nas}, lg.Path, dest, 0, 0); err == nil {
			t.Error("the rival upload should fail")
		}
	}}
	if err := Upload(r, lg.Path, dest, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := nas.Get(dest); string(got) != string(want) {
		t.Errorf("log = %q, want %q", got, want)
	}
	if p := nas.Paths(); len(p) != 1 {
		t.Errorf("temporary file left behind: %v", p)
	}
}
