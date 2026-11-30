package applog

import (
	"errors"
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
