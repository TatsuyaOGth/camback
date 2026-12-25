package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TatsuyaOGth/camback/internal/applog"
	"github.com/TatsuyaOGth/camback/internal/config"
	"github.com/TatsuyaOGth/camback/internal/exifscan"
	"github.com/TatsuyaOGth/camback/internal/meta"
	"github.com/TatsuyaOGth/camback/internal/plan"
	"github.com/TatsuyaOGth/camback/internal/testutil"
	"github.com/TatsuyaOGth/camback/internal/transport"
	"github.com/TatsuyaOGth/camback/internal/transport/fake"
	"github.com/TatsuyaOGth/camback/internal/transport/sftp"
)

const testConfig = `
[remote.nas]
host = "nas.test"
user = "me"

[[camera]]
id = "GR3x"
match = [{ make = "RICOH IMAGING COMPANY, LTD.", model = "RICOH GR IIIx" }]
remote = "nas"
dest = "/photo/GR3x"

[[camera]]
id = "XE4"
match = [{ make = "FUJIFILM", model = "X-E4" }]
remote = "nas"
dest = "/photo/X-E4"
`

type env struct {
	t     *testing.T
	cfg   string
	card  string
	nas   *fake.FS
	stdin *os.File
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if meta.Check() != nil {
		t.Skip("exiftool not installed")
	}
	home := t.TempDir() // keep logs out of the real home directory
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LocalAppData", home)
	t.Setenv("XDG_STATE_HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte(testConfig), 0o644)
	card := filepath.Join(dir, "card")
	testutil.WriteJPEG(t, filepath.Join(card, "DCIM", "100RICOH", "R0001.JPG"), "RICOH IMAGING COMPANY, LTD.", "RICOH GR IIIx")
	os.WriteFile(filepath.Join(card, "DCIM", "100RICOH", "R0001.DNG"), []byte("raw without exif"), 0o644)

	nas := fake.New()
	nas.HashSupported = true
	old := dialFunc
	dialFunc = func(context.Context, config.Remote, sftp.Prompter) (transport.Transport, error) { return nas, nil }
	t.Cleanup(func() { dialFunc = old })

	// stdin that is not a terminal: any prompt fails instead of blocking.
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close() })
	return &env{t: t, cfg: cfg, card: card, nas: nas, stdin: stdin}
}

func (e *env) run(args ...string) (int, string) {
	var out bytes.Buffer
	args = append([]string{"--config", e.cfg, "--source", e.card}, args...)
	code := executeWith(context.Background(), args, e.stdin, &out, &out)
	return code, out.String()
}

func TestRunEndToEnd(t *testing.T) {
	e := newEnv(t)

	code, out := e.run("--dry-run")
	if code != ExitOK || !strings.Contains(out, "Camera : GR3x") || !strings.Contains(out, "Dry run") {
		t.Fatalf("dry-run: code %d\n%s", code, out)
	}
	if len(e.nas.Paths()) != 0 {
		t.Fatalf("dry-run wrote files: %v", e.nas.Paths())
	}

	// Without --yes, a non-interactive stdin cannot confirm.
	if code, out := e.run(); code != ExitFailure || !strings.Contains(out, "--yes") {
		t.Fatalf("no --yes: code %d\n%s", code, out)
	}

	code, out = e.run("--yes")
	if code != ExitOK || !strings.Contains(out, "Done: 2 files") {
		t.Fatalf("run: code %d\n%s", code, out)
	}
	if _, ok := e.nas.Get("/photo/GR3x/DCIM/100RICOH/R0001.DNG"); !ok {
		t.Errorf("DNG not transferred: %v", e.nas.Paths())
	}
	logDir, err := applog.Dir() // per-OS location, inside the test's temporary home
	if err != nil {
		t.Fatal(err)
	}
	if logs, _ := filepath.Glob(filepath.Join(logDir, "*.jsonl")); len(logs) != 1 {
		t.Errorf("expected one log file in %s, got %v", logDir, logs)
	}

	code, out = e.run("--yes")
	if code != ExitOK || !strings.Contains(out, "Nothing to transfer") {
		t.Fatalf("rerun: code %d\n%s", code, out)
	}
}

func TestRunJobs(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []string{"9", "-1", "0"} {
		if code, out := e.run("--yes", "--jobs", bad); code != ExitFailure || !strings.Contains(out, "--jobs must be between 1 and 8") {
			t.Errorf("--jobs %s: code %d\n%s", bad, code, out)
		}
	}
	if len(e.nas.Paths()) != 0 {
		t.Fatalf("rejected runs wrote files: %v", e.nas.Paths())
	}
	if code, out := e.run("--yes", "-j", "1"); code != ExitOK || !strings.Contains(out, "Done: 2 files") {
		t.Fatalf("-j 1: code %d\n%s", code, out)
	}
}

func TestRunConflict(t *testing.T) {
	e := newEnv(t)
	e.nas.Put("/photo/GR3x/DCIM/100RICOH/R0001.DNG", []byte("a different photo"), time.Now())
	code, out := e.run("--yes")
	t.Log("\n" + out) // visible with go test -v
	if code != ExitConflict || !strings.Contains(out, "CONFLICT") || !strings.Contains(out, "nothing was transferred") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if len(e.nas.Paths()) != 1 {
		t.Errorf("nothing else should be written: %v", e.nas.Paths())
	}
}

func TestRunOnConflict(t *testing.T) {
	e := newEnv(t)
	e.nas.Put("/photo/GR3x/DCIM/100RICOH/R0001.DNG", []byte("a different photo"), time.Now().Add(-time.Hour))

	if code, out := e.run("--yes", "--on-conflict", "overwrite"); code != ExitFailure || !strings.Contains(out, "--on-conflict must be") {
		t.Fatalf("bad value: code %d\n%s", code, out)
	}
	code, out := e.run("--yes")
	if code != ExitConflict || !strings.Contains(out, "--on-conflict skip or rename") {
		t.Fatalf("abort: code %d\n%s", code, out)
	}

	code, out = e.run("--yes", "--on-conflict", "skip")
	t.Log("\n" + out)
	if code != ExitOK || !strings.Contains(out, "SKIP (conflicting files") || !strings.Contains(out, "Warning: 1 file skipped") {
		t.Fatalf("skip: code %d\n%s", code, out)
	}
	if _, ok := e.nas.Get("/photo/GR3x/DCIM/100RICOH/R0001.JPG"); !ok {
		t.Errorf("JPG not transferred: %v", e.nas.Paths())
	}
	if data, _ := e.nas.Get("/photo/GR3x/DCIM/100RICOH/R0001.DNG"); string(data) != "a different photo" {
		t.Errorf("skipped file was changed: %q", data)
	}

	// Nothing left but the skipped file: no question to ask, and it is still logged.
	code, out = e.run("--on-conflict", "skip")
	if code != ExitOK || !strings.Contains(out, "Nothing to transfer.\nLog: ") || !strings.Contains(out, "Warning: 1 file skipped") {
		t.Fatalf("skip only: code %d\n%s", code, out)
	}
	logDir, err := applog.Dir()
	if err != nil {
		t.Fatal(err)
	}
	logs, _ := filepath.Glob(filepath.Join(logDir, "*.jsonl"))
	if len(logs) != 2 {
		t.Fatalf("expected a log per run with a skipped file, got %v", logs)
	}
	var found bool
	for _, l := range logs {
		data, _ := os.ReadFile(l)
		found = found || strings.Count(string(data), `"msg":"skipped"`) == 1 && !strings.Contains(string(data), `"msg":"transferred"`)
	}
	if !found {
		t.Errorf("no log records the skipped file of the run that transferred nothing")
	}

	fi, err := os.Stat(filepath.Join(e.card, "DCIM", "100RICOH", "R0001.DNG"))
	if err != nil {
		t.Fatal(err)
	}
	renamed := transport.Path("/photo/GR3x/DCIM/100RICOH/" + plan.RenamedName("R0001.DNG", fi.ModTime()))
	code, out = e.run("--yes", "--on-conflict", "rename")
	if code != ExitOK || !strings.Contains(out, "Done: 1 file") {
		t.Fatalf("rename: code %d\n%s", code, out)
	}
	if data, _ := e.nas.Get(renamed); string(data) != "raw without exif" {
		t.Errorf("%s = %q; files: %v", renamed, data, e.nas.Paths())
	}
	if data, _ := e.nas.Get("/photo/GR3x/DCIM/100RICOH/R0001.DNG"); string(data) != "a different photo" {
		t.Errorf("existing file was changed: %q", data)
	}

	// Saved under the timestamped name: no longer a conflict, whatever on_conflict says.
	if code, out := e.run("--yes"); code != ExitOK || !strings.Contains(out, "Nothing to transfer: everything") {
		t.Fatalf("rerun: code %d\n%s", code, out)
	}
}

func TestRunOnConflictConfig(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(e.cfg, []byte(testConfig+"\n[defaults]\non_conflict = \"skip\"\n"), 0o644)
	e.nas.Put("/photo/GR3x/DCIM/100RICOH/R0001.DNG", []byte("a different photo"), time.Now().Add(-time.Hour))

	// The flag wins over the config.
	if code, out := e.run("--dry-run", "--on-conflict", "abort"); code != ExitConflict {
		t.Fatalf("flag: code %d\n%s", code, out)
	}
	if code, out := e.run("--dry-run"); code != ExitOK || !strings.Contains(out, "SKIP") {
		t.Fatalf("config: code %d\n%s", code, out)
	}
}

func TestRunMixedCameras(t *testing.T) {
	e := newEnv(t)
	testutil.WriteJPEG(t, filepath.Join(e.card, "DCIM", "100_FUJI", "DSCF0001.JPG"), "FUJIFILM", "X-E4")
	code, out := e.run("--yes")
	if code != ExitFailure || !strings.Contains(out, "more than one camera") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestRunExifCache(t *testing.T) {
	e := newEnv(t)
	cacheDir, err := exifscan.Dir() // inside the test's temporary home
	if err != nil {
		t.Fatal(err)
	}

	// Turned off by the flag or the config: no cache is read or written.
	if code, out := e.run("--dry-run", "--no-exif-cache"); code != ExitOK || strings.Contains(out, "EXIF cache") {
		t.Fatalf("--no-exif-cache: code %d\n%s", code, out)
	}
	os.WriteFile(e.cfg, []byte(testConfig+"\n[defaults]\nexif_cache = false\n"), 0o644)
	if code, out := e.run("--dry-run"); code != ExitOK || strings.Contains(out, "EXIF cache") {
		t.Fatalf("exif_cache = false: code %d\n%s", code, out)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("cache directory created while the cache was off: %v", err)
	}

	// On by default. Only the JPG has EXIF, so only the JPG is cached.
	os.WriteFile(e.cfg, []byte(testConfig), 0o644)
	if code, out := e.run("--dry-run"); code != ExitOK || strings.Contains(out, "EXIF cache") {
		t.Fatalf("first run: code %d\n%s", code, out)
	}
	code, out := e.run("--dry-run")
	if code != ExitOK || !strings.Contains(out, "Camera : GR3x  (EXIF matched 1 of 2 media files; 1 from the EXIF cache)") {
		t.Fatalf("second run: code %d\n%s", code, out)
	}
	if files, _ := filepath.Glob(filepath.Join(cacheDir, "exif-*.json")); len(files) != 1 {
		t.Errorf("expected one cache file in %s, got %v", cacheDir, files)
	}

	// A new file from another camera is still caught.
	testutil.WriteJPEG(t, filepath.Join(e.card, "DCIM", "100_FUJI", "DSCF0001.JPG"), "FUJIFILM", "X-E4")
	if code, out := e.run("--dry-run"); code != ExitFailure || !strings.Contains(out, "more than one camera") {
		t.Fatalf("mixed: code %d\n%s", code, out)
	}
}

func TestRunExifCheckSample(t *testing.T) {
	e := newEnv(t)
	if code, out := e.run("--dry-run", "--exif-check", "some"); code != ExitFailure || !strings.Contains(out, `--exif-check must be "all" or "sample"`) {
		t.Fatalf("bad value: code %d\n%s", code, out)
	}

	// Between the first and the last JPG of the folder, another camera's
	// photo is not checked: the risk exif_check = "sample" accepts.
	dir := filepath.Join(e.card, "DCIM", "100RICOH")
	testutil.WriteJPEG(t, filepath.Join(dir, "R0002.JPG"), "FUJIFILM", "X-E4")
	testutil.WriteJPEG(t, filepath.Join(dir, "R0003.JPG"), "RICOH IMAGING COMPANY, LTD.", "RICOH GR IIIx")
	if code, out := e.run("--dry-run", "--no-exif-cache"); code != ExitFailure || !strings.Contains(out, "more than one camera") {
		t.Fatalf("all: code %d\n%s", code, out)
	}
	code, out := e.run("--dry-run", "--no-exif-cache", "--exif-check", "sample")
	want := "Camera : GR3x  (EXIF matched 2 of 3 checked out of 4 media files; 1 not checked: exif_check = sample)"
	if code != ExitOK || !strings.Contains(out, want) {
		t.Fatalf("sample: code %d\n%s", code, out)
	}

	// The config can turn it on, and the flag back off.
	os.WriteFile(e.cfg, []byte(testConfig+"\n[defaults]\nexif_check = \"sample\"\nexif_cache = false\n"), 0o644)
	if code, out := e.run("--dry-run"); code != ExitOK || !strings.Contains(out, "not checked") {
		t.Fatalf("config: code %d\n%s", code, out)
	}
	if code, out := e.run("--dry-run", "--exif-check", "all"); code != ExitFailure || !strings.Contains(out, "more than one camera") {
		t.Fatalf("flag over config: code %d\n%s", code, out)
	}
}

func TestInspect(t *testing.T) {
	e := newEnv(t)
	testutil.WriteJPEG(t, filepath.Join(e.card, "DCIM", "100", "X.JPG"), "SONY", "DSC-RX100M7")
	var out bytes.Buffer
	code := executeWith(context.Background(), []string{"--config", e.cfg, "inspect", e.card}, e.stdin, &out, &out)
	s := out.String()
	if code != ExitOK {
		t.Fatalf("code %d\n%s", code, s)
	}
	for _, want := range []string{"camera: GR3x", "no EXIF Make/Model", `{ make = "SONY", model = "DSC-RX100M7" },`} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
}

func TestInspectEmptyCard(t *testing.T) {
	e := newEnv(t)
	empty := t.TempDir()
	os.MkdirAll(filepath.Join(empty, "PRIVATE", "M4ROOT"), 0o755)
	os.WriteFile(filepath.Join(empty, "PRIVATE", "M4ROOT", "MEDIAPRO.XML"), []byte("<x/>"), 0o644)
	var out bytes.Buffer
	code := executeWith(context.Background(), []string{"--config", e.cfg, "inspect", empty}, e.stdin, &out, &out)
	s := out.String()
	if code != ExitOK || !strings.Contains(s, "1 other file") || !strings.Contains(s, "no DCIM folder") {
		t.Fatalf("code %d\n%s", code, s)
	}
}

// localLogs returns the log files on this PC.
func localLogs(t *testing.T) []string {
	t.Helper()
	logDir, err := applog.Dir()
	if err != nil {
		t.Fatal(err)
	}
	logs, _ := filepath.Glob(filepath.Join(logDir, "*.jsonl"))
	return logs
}

// nasLogs returns the files under /logs on the NAS.
func (e *env) nasLogs() []transport.Path {
	var out []transport.Path
	for _, p := range e.nas.Paths() {
		if strings.HasPrefix(string(p), "/logs/") {
			out = append(out, p)
		}
	}
	return out
}

func TestRunLogDir(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(e.cfg, []byte(strings.Replace(testConfig, `user = "me"`, "user = \"me\"\nlog_dir = \"/logs\"", 1)), 0o644)

	if code, out := e.run("--dry-run"); code != ExitOK || len(e.nasLogs()) != 0 {
		t.Fatalf("dry-run: code %d, logs %v\n%s", code, e.nasLogs(), out)
	}

	code, out := e.run("--yes")
	if code != ExitOK {
		t.Fatalf("run: code %d\n%s", code, out)
	}
	logs, nasLogs := localLogs(t), e.nasLogs()
	if len(logs) != 1 || len(nasLogs) != 1 {
		t.Fatalf("expected one log on the PC and one on the NAS, got %v and %v", logs, nasLogs)
	}
	year := time.Now().Format("2006")
	if want := "/logs/" + year + "/" + filepath.Base(logs[0]); string(nasLogs[0]) != want {
		t.Errorf("NAS log at %s, want %s", nasLogs[0], want)
	}
	if !strings.Contains(out, "Log: "+logs[0]+"\nLog on the NAS: "+string(nasLogs[0])) {
		t.Errorf("output does not say where the logs are:\n%s", out)
	}
	local, _ := os.ReadFile(logs[0])
	remote, _ := e.nas.Get(nasLogs[0])
	if string(local) != string(remote) {
		t.Errorf("NAS log differs from the local one:\n%s\n---\n%s", remote, local)
	}
	for _, want := range []string{`"msg":"start"`, `"hostname":"`, `"version":"`, `"msg":"end"`} {
		if !strings.Contains(string(remote), want) {
			t.Errorf("NAS log lacks %s:\n%s", want, remote)
		}
	}

	// A run that fails still leaves its log on the NAS.
	testutil.WriteJPEG(t, filepath.Join(e.card, "DCIM", "100RICOH", "R0002.JPG"), "RICOH IMAGING COMPANY, LTD.", "RICOH GR IIIx")
	e.nas.CorruptWrites = true
	code, out = e.run("--yes")
	if code != ExitFailure || !strings.Contains(out, "Transferred 0 of 1 files before stopping.\nLog: ") || !strings.Contains(out, "Log on the NAS: ") {
		t.Fatalf("failed run: code %d\n%s", code, out)
	}
	if n := len(e.nasLogs()); n != 2 {
		t.Fatalf("expected two logs on the NAS, got %v", e.nasLogs())
	}
	var failed bool
	for _, p := range e.nasLogs() {
		data, _ := e.nas.Get(p)
		failed = failed || strings.Contains(string(data), `"msg":"transfer failed"`)
	}
	if !failed {
		t.Error("no NAS log records the failed transfer")
	}
}

func TestRunLogDirFails(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(e.cfg, []byte(strings.Replace(testConfig, `user = "me"`, "user = \"me\"\nlog_dir = \"/logs\"", 1)), 0o644)
	e.nas.Put("/logs", []byte("a file in the way"), time.Now())

	code, out := e.run("--yes")
	if code != ExitOK || !strings.Contains(out, "Done: 2 files") {
		t.Fatalf("a log that cannot be copied must not fail the run: code %d\n%s", code, out)
	}
	if !strings.Contains(out, "Warning: the log was not copied to the NAS (log_dir): mkdir /logs/") || strings.Contains(out, "Log on the NAS") {
		t.Errorf("no warning:\n%s", out)
	}
	if logs := localLogs(t); len(logs) != 1 {
		t.Errorf("expected the log on the PC, got %v", logs)
	}
}

// hangingLogs is a NAS that never answers when a log is written, like one
// whose connection died during the transfer.
type hangingLogs struct {
	*fake.FS
	release chan struct{}
}

func (h *hangingLogs) Create(p transport.Path) (io.WriteCloser, error) {
	if strings.HasPrefix(string(p), "/logs/") {
		<-h.release
	}
	return h.FS.Create(p)
}

func TestRunLogDirTimeout(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(e.cfg, []byte(strings.Replace(testConfig, `user = "me"`, "user = \"me\"\nlog_dir = \"/logs\"", 1)), 0o644)
	h := &hangingLogs{FS: e.nas, release: make(chan struct{})}
	defer close(h.release)
	dialFunc = func(context.Context, config.Remote, sftp.Prompter) (transport.Transport, error) { return h, nil }
	old := logUploadTimeout
	logUploadTimeout = 50 * time.Millisecond
	t.Cleanup(func() { logUploadTimeout = old })

	code, out := e.run("--yes")
	if code != ExitOK || !strings.Contains(out, "the NAS did not answer within 50ms") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

// logDirConfig is testConfig with log_dir set.
func logDirConfig(dir string) []byte {
	return []byte(strings.Replace(testConfig, `user = "me"`, "user = \"me\"\nlog_dir = \""+dir+"\"", 1))
}

// queuedLogs counts the unsent logs of remote "nas".
func queuedLogs(t *testing.T) int {
	t.Helper()
	dir, err := applog.OutboxDir()
	if err != nil {
		t.Fatal(err)
	}
	p, err := applog.Outbox{Dir: dir}.List("nas")
	if err != nil {
		t.Fatal(err)
	}
	return len(p)
}

func TestRunSendsPendingLogs(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(e.cfg, logDirConfig("/logs"), 0o644)
	e.nas.Put("/logs", []byte("a file in the way"), time.Now())
	if code, out := e.run("--yes"); code != ExitOK || !strings.Contains(out, "the next run that connects will send it") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if n := queuedLogs(t); n != 1 {
		t.Fatalf("%d logs queued, want 1", n)
	}

	// Still in the way: the log stays queued, and the run does not fail.
	code, out := e.run("--yes")
	if code != ExitOK || !strings.Contains(out, "Warning: 1 log of earlier runs not copied to the NAS") || queuedLogs(t) != 1 {
		t.Fatalf("code %d, %d queued\n%s", code, queuedLogs(t), out)
	}

	e.nas.Remove("/logs")
	// --dry-run writes nothing to the NAS.
	if code, out := e.run("--dry-run"); code != ExitOK || len(e.nasLogs()) != 0 || queuedLogs(t) != 1 {
		t.Fatalf("dry-run: code %d, logs %v\n%s", code, e.nasLogs(), out)
	}
	// Sent even when there is nothing to transfer, and so no new log.
	code, out = e.run("--yes")
	if code != ExitOK || !strings.Contains(out, "Nothing to transfer") || !strings.Contains(out, "Sent 1 log of earlier runs to the NAS.") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if len(e.nasLogs()) != 1 || queuedLogs(t) != 0 {
		t.Fatalf("logs on the NAS %v, %d queued", e.nasLogs(), queuedLogs(t))
	}
	if _, out := e.run("--yes"); strings.Contains(out, "earlier runs") {
		t.Errorf("sent twice:\n%s", out)
	}
}

func TestRunSendsPendingLogsAfterTransfer(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(e.cfg, logDirConfig("/logs"), 0o644)
	e.nas.Put("/logs", []byte("a file in the way"), time.Now())
	e.run("--yes")

	// log_dir changed in the meantime: the old log goes to the new place.
	os.WriteFile(e.cfg, logDirConfig("/logs/new"), 0o644)
	e.nas.Remove("/logs")
	testutil.WriteJPEG(t, filepath.Join(e.card, "DCIM", "100RICOH", "R0002.JPG"), "RICOH IMAGING COMPANY, LTD.", "RICOH GR IIIx")
	code, out := e.run("--yes")
	if code != ExitOK || !strings.Contains(out, "Log on the NAS: ") || !strings.Contains(out, "Sent 1 log of earlier runs") {
		t.Fatalf("code %d\n%s", code, out)
	}
	logs := e.nasLogs()
	if len(logs) != 2 || !strings.HasPrefix(string(logs[0]), "/logs/new/") || !strings.HasPrefix(string(logs[1]), "/logs/new/") {
		t.Errorf("logs on the NAS: %v", logs)
	}
}

func TestRunPendingLogsTimeout(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(e.cfg, logDirConfig("/logs"), 0o644)
	e.nas.Put("/logs", []byte("a file in the way"), time.Now())
	e.run("--yes")
	e.nas.Remove("/logs")

	h := &hangingLogs{FS: e.nas, release: make(chan struct{})}
	defer close(h.release)
	dialFunc = func(context.Context, config.Remote, sftp.Prompter) (transport.Transport, error) { return h, nil }
	old := pendingLogsTimeout
	pendingLogsTimeout = 50 * time.Millisecond
	t.Cleanup(func() { pendingLogsTimeout = old })
	code, out := e.run("--yes")
	if code != ExitOK || !strings.Contains(out, "1 log of earlier runs not copied to the NAS (log_dir): stopped after 50ms") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if n := queuedLogs(t); n != 1 {
		t.Errorf("%d logs queued, want 1", n)
	}
}

// useLocalRemote points the config at a folder of this PC.
func (e *env) useLocalRemote(root string) {
	cfg := strings.Replace(testConfig, "host = \"nas.test\"\nuser = \"me\"", "type = \"local\"\nlog_dir = \"/logs\"\nroot = '"+root+"'", 1)
	os.WriteFile(e.cfg, []byte(cfg), 0o644)
	dialFunc = func(context.Context, config.Remote, sftp.Prompter) (transport.Transport, error) {
		e.t.Error("a local remote must not use SFTP")
		return e.nas, nil
	}
}

func TestRunLocalRemote(t *testing.T) {
	e := newEnv(t)
	root := t.TempDir()
	share := filepath.Join(root, "share")
	e.useLocalRemote(share)

	// Not mounted: stop, and do not create the folder.
	if code, out := e.run("--yes"); code != ExitFailure || !strings.Contains(out, "mounted?") {
		t.Fatalf("not mounted: code %d\n%s", code, out)
	}
	if _, err := os.Stat(share); !os.IsNotExist(err) {
		t.Fatal("the missing root was created")
	}

	os.Mkdir(share, 0o755)
	code, out := e.run("--yes")
	t.Log("\n" + out)
	photos := filepath.Join(share, "photo", "GR3x")
	if code != ExitOK || !strings.Contains(out, "Done: 2 files") || !strings.Contains(out, "verified by read-back") ||
		!strings.Contains(out, "Dest   : "+photos+"\n") || !strings.Contains(out, "Log on the destination: "+filepath.Join(share, "logs")) {
		t.Fatalf("code %d\n%s", code, out)
	}
	if strings.Contains(out, "Warning") {
		t.Errorf("unexpected warning:\n%s", out)
	}
	dng := filepath.Join(photos, "DCIM", "100RICOH", "R0001.DNG")
	if data, err := os.ReadFile(dng); string(data) != "raw without exif" {
		t.Errorf("DNG = %q, %v", data, err)
	}
	if code, out := e.run("--yes"); code != ExitOK || !strings.Contains(out, "Nothing to transfer") {
		t.Fatalf("rerun: code %d\n%s", code, out)
	}

	os.WriteFile(dng, []byte("a different photo"), 0o644)
	if code, out := e.run("--yes"); code != ExitConflict {
		t.Fatalf("conflict: code %d\n%s", code, out)
	}
}

func TestRunLocalRemoteInSource(t *testing.T) {
	e := newEnv(t)
	e.useLocalRemote(e.card)
	code, out := e.run("--yes")
	if code != ExitFailure || !strings.Contains(out, "is inside the source") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(e.card, "photo")); !os.IsNotExist(err) {
		t.Error("something was written to the card")
	}
}
