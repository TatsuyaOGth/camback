package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/zalando/go-keyring"

	"github.com/TatsuyaOGth/camback/internal/config"
	"github.com/TatsuyaOGth/camback/internal/credential"
	"github.com/TatsuyaOGth/camback/internal/transport"
	"github.com/TatsuyaOGth/camback/internal/transport/sftp"
)

const loginAccount = "me@nas.test:22"

// errStoreLocked is a D-Bus error, so that Linux without a session bus does not
// take it for a missing store.
var errStoreLocked = *dbus.NewError("org.freedesktop.Secret.Error.IsLocked", []any{"store is locked"})

// loginEnv runs commands with an in-memory credential store and a NAS whose
// password is "pw".
type loginEnv struct {
	t     *testing.T
	cfg   string
	typed string // the password the user types
}

func newLoginEnv(t *testing.T, extraConfig string) *loginEnv {
	t.Helper()
	keyring.MockInit()
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte(testConfig+extraConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &loginEnv{t: t, cfg: cfg, typed: "pw"}
	old := askPasswordFunc
	askPasswordFunc = func(context.Context, config.Remote, sftp.Prompter) (string, error) {
		if e.typed != "pw" {
			return "", errors.New("the NAS did not accept the password")
		}
		return e.typed, nil
	}
	t.Cleanup(func() { askPasswordFunc = old })
	return e
}

func (e *loginEnv) run(args ...string) (int, string) {
	e.t.Helper()
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		e.t.Fatal(err)
	}
	defer stdin.Close()
	var out bytes.Buffer
	code := executeWith(context.Background(), append([]string{"--config", e.cfg}, args...), stdin, &out, &out)
	return code, out.String()
}

func TestLoginLogout(t *testing.T) {
	e := newLoginEnv(t, "")
	code, out := e.run("login")
	if code != ExitOK || !strings.Contains(out, "Saved the password for "+loginAccount) {
		t.Fatalf("login: code %d\n%s", code, out)
	}
	if pw, err := credential.Get(loginAccount); pw != "pw" || err != nil {
		t.Errorf("saved %q, %v", pw, err)
	}

	// A wrong password does not replace the saved one.
	e.typed = "wrong"
	if code, out := e.run("login", "nas"); code != ExitFailure || !strings.Contains(out, "did not accept the password") {
		t.Errorf("wrong password: code %d\n%s", code, out)
	}
	if pw, _ := credential.Get(loginAccount); pw != "pw" {
		t.Errorf("a failed login changed the saved password to %q", pw)
	}

	if code, out := e.run("logout"); code != ExitOK || !strings.Contains(out, "Removed the password for "+loginAccount) {
		t.Errorf("logout: code %d\n%s", code, out)
	}
	if _, err := credential.Get(loginAccount); !errors.Is(err, credential.ErrNotFound) {
		t.Errorf("after logout: %v", err)
	}
	if code, out := e.run("logout"); code != ExitOK || !strings.Contains(out, "No password is saved for "+loginAccount) {
		t.Errorf("second logout: code %d\n%s", code, out)
	}
}

func TestLoginChoosesRemote(t *testing.T) {
	e := newLoginEnv(t, `
[remote.share]
type = "local"
root = '/share'
`)
	if code, out := e.run("login"); code != ExitOK {
		t.Errorf("a local remote needs no choice: code %d\n%s", code, out)
	}
	if code, out := e.run("login", "share"); code != ExitFailure || !strings.Contains(out, "is a folder on this PC") {
		t.Errorf("local remote: code %d\n%s", code, out)
	}
	if code, out := e.run("logout", "typo"); code != ExitFailure || !strings.Contains(out, `remote "typo" is not in the config (SFTP remotes: nas)`) {
		t.Errorf("unknown remote: code %d\n%s", code, out)
	}

	e = newLoginEnv(t, "\n[remote.b]\nhost = \"b.test\"\nuser = \"me\"\n")
	for _, cmd := range []string{"login", "logout"} {
		if code, out := e.run(cmd); code != ExitFailure || !strings.Contains(out, "name one of: b, nas") {
			t.Errorf("%s with two remotes: code %d\n%s", cmd, code, out)
		}
	}
	if code, out := e.run("login", "b"); code != ExitOK || !strings.Contains(out, "me@b.test:22") {
		t.Errorf("login b: code %d\n%s", code, out)
	}
}

func TestLoginStoreFails(t *testing.T) {
	e := newLoginEnv(t, "")
	keyring.MockInitWithError(errStoreLocked)
	if code, out := e.run("login"); code != ExitFailure || !strings.Contains(out, "could not be saved: store is locked") {
		t.Errorf("login: code %d\n%s", code, out)
	}
	if code, out := e.run("logout"); code != ExitFailure || !strings.Contains(out, "store is locked") {
		t.Errorf("logout: code %d\n%s", code, out)
	}
}

func TestSavedPasswordPrompter(t *testing.T) {
	keyring.MockInit()
	var out bytes.Buffer
	p := newTermPrompter(context.Background(), os.Stdin, &out)
	if pw := p.SavedPassword(loginAccount); pw != "" || out.Len() != 0 {
		t.Errorf("nothing saved: got %q, output %q", pw, out.String())
	}
	if err := credential.Set(loginAccount, "pw"); err != nil {
		t.Fatal(err)
	}
	if pw := p.SavedPassword(loginAccount); pw != "pw" || out.Len() != 0 {
		t.Errorf("got %q, output %q", pw, out.String())
	}
	keyring.MockInitWithError(errStoreLocked)
	if pw := p.SavedPassword(loginAccount); pw != "" || !strings.Contains(out.String(), "Warning: cannot read the saved password for "+loginAccount+": store is locked") {
		t.Errorf("got %q, output %q", pw, out.String())
	}
}

func TestDoctorSavedPasswordRejected(t *testing.T) {
	e := newDoctorEnv(t)
	dialTraceFunc = func(_ context.Context, _ config.Remote, _ sftp.Prompter, tr *sftp.Trace) (transport.Transport, error) {
		tr.Addrs = []string{"192.0.2.1"}
		tr.Remote = "192.0.2.1:22"
		tr.HostKey = newTestHostKey(t)
		tr.SavedRejected = true
		tr.Auth = "password"
		return e.nas, nil
	}
	code, out := e.doctor()
	if code != ExitOK {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	wantLines(t, out, "WARN  saved password: the NAS did not accept it", "fix: run camback login", "OK    login: password (")
}
