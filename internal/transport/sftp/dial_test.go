package sftp

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	psftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/TatsuyaOGth/camback/internal/config"
)

// scriptedPrompter answers Password prompts from a queue and records them.
type scriptedPrompter struct {
	saved    map[string]string // by account
	answers  []string
	prompts  []string
	warnings []string
}

func (s *scriptedPrompter) Password(prompt string) (string, error) {
	s.prompts = append(s.prompts, prompt)
	if len(s.answers) == 0 {
		return "", errors.New("no more answers")
	}
	a := s.answers[0]
	s.answers = s.answers[1:]
	return a, nil
}

func (s *scriptedPrompter) SavedPassword(account string) string { return s.saved[account] }

func (s *scriptedPrompter) Confirm(string) (bool, error) { return true, nil } // trust the test host key
func (s *scriptedPrompter) Warn(msg string)              { s.warnings = append(s.warnings, msg) }

func (s *scriptedPrompter) asked(substr string) int {
	n := 0
	for _, p := range s.prompts {
		if strings.Contains(p, substr) {
			n++
		}
	}
	return n
}

// startServer runs an in-process SSH server with an SFTP subsystem.
// acceptKey (may be nil) is accepted for public key auth, password for
// password auth.
func startServer(t *testing.T, acceptKey ssh.PublicKey, password string) int {
	t.Helper()
	return startServerWith(t, acceptKey, password, nil)
}

// startServerWith is startServer with a chance to change the server config.
func startServerWith(t *testing.T, acceptKey ssh.PublicKey, password string, tweak func(*ssh.ServerConfig)) int {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if acceptKey != nil && bytes.Equal(k.Marshal(), acceptKey.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("key not authorized")
		},
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == password {
				return nil, nil
			}
			return nil, errors.New("wrong password")
		},
	}
	cfg.AddHostKey(hostSigner)
	if tweak != nil {
		tweak(cfg)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(conn, cfg)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func serveConn(conn net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			nc.Reject(ssh.UnknownChannelType, "")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range creqs {
				ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp"
				req.Reply(ok, nil)
				if ok {
					srv, err := psftp.NewServer(ch)
					if err == nil {
						go func() { srv.Serve(); ch.Close() }()
					}
				}
			}
		}()
	}
}

// encryptedKey writes a passphrase-protected key and returns its path and
// public key.
func encryptedKey(t *testing.T, dir, passphrase string) (string, ssh.PublicKey) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test", []byte(passphrase))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "id_test")
	if err := os.WriteFile(p, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	sshPub, _ := ssh.NewPublicKey(pub)
	return p, sshPub
}

func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SSH_AUTH_SOCK", "")
	return home
}

func dialTest(t *testing.T, port int, keyPath string, p Prompter) error {
	t.Helper()
	c, err := Dial(t.Context(), config.Remote{Host: "127.0.0.1", Port: port, User: "u", IdentityFile: keyPath}, p)
	if err == nil {
		c.Close()
	}
	return err
}

func TestDialEncryptedKeyAccepted(t *testing.T) {
	home := isolateHome(t)
	keyPath, pub := encryptedKey(t, home, "s3cret")
	port := startServer(t, pub, "")

	p := &scriptedPrompter{answers: []string{"wrong", "s3cret"}}
	if err := dialTest(t, port, keyPath, p); err != nil {
		t.Fatal(err)
	}
	if p.asked("passphrase") != 2 || p.asked("password") != 0 {
		t.Errorf("prompts = %q", p.prompts)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".ssh", "known_hosts")); !bytes.Contains(data, []byte("[127.0.0.1]:")) {
		t.Errorf("host key not recorded: %q", data)
	}
}

func TestDialEncryptedKeyNotAcceptedIsNeverUnlocked(t *testing.T) {
	home := isolateHome(t)
	keyPath, _ := encryptedKey(t, home, "s3cret")
	port := startServer(t, nil, "pw") // server only knows the password

	p := &scriptedPrompter{answers: []string{"pw"}}
	if err := dialTest(t, port, keyPath, p); err != nil {
		t.Fatal(err)
	}
	if p.asked("passphrase") != 0 || p.asked("password") != 1 {
		t.Errorf("the passphrase of a key the server does not accept must not be asked: %q", p.prompts)
	}
}

func TestDialSkippedKeyFallsBackToPassword(t *testing.T) {
	home := isolateHome(t)
	keyPath, pub := encryptedKey(t, home, "s3cret")
	port := startServer(t, pub, "pw")

	p := &scriptedPrompter{answers: []string{"", "pw"}} // empty passphrase = skip
	if err := dialTest(t, port, keyPath, p); err != nil {
		t.Fatal(err)
	}
	if p.asked("passphrase") != 1 || p.asked("password") != 1 {
		t.Errorf("prompts = %q", p.prompts)
	}
}

func TestDialSkipsUnparsableKnownHostsLine(t *testing.T) {
	home := isolateHome(t)
	keyPath, pub := encryptedKey(t, home, "s3cret")
	port := startServer(t, pub, "pw")
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	os.WriteFile(filepath.Join(home, ".ssh", "known_hosts"), []byte("bad.example ssh-ed25519 !!!\n"), 0o600)

	// Skipping the key makes Dial connect twice; the warning is shown once.
	p := &scriptedPrompter{answers: []string{"", "pw"}}
	if err := dialTest(t, port, keyPath, p); err != nil {
		t.Fatal(err)
	}
	if len(p.warnings) != 1 || !strings.Contains(p.warnings[0], "line 1 is ignored") {
		t.Errorf("warnings = %q", p.warnings)
	}
}

func traceTest(t *testing.T, r config.Remote, p Prompter) (*Trace, error) {
	t.Helper()
	tr := &Trace{}
	c, err := DialTrace(t.Context(), r, p, tr)
	if err == nil {
		c.Close()
	}
	return tr, err
}

func TestTracePassword(t *testing.T) {
	isolateHome(t)
	port := startServer(t, nil, "pw")
	tr, err := traceTest(t, config.Remote{Host: "127.0.0.1", Port: port, User: "u"}, &scriptedPrompter{answers: []string{"pw"}})
	if err != nil {
		t.Fatal(err)
	}
	if tr.Failed != 0 || tr.Auth != "password" || !tr.HostKeyAdded || tr.HostKey == nil {
		t.Errorf("trace = %+v", tr)
	}
	if len(tr.Addrs) != 1 || tr.Addrs[0] != "127.0.0.1" || !strings.HasPrefix(tr.Remote, "127.0.0.1:") {
		t.Errorf("addrs = %q, remote = %q", tr.Addrs, tr.Remote)
	}

	// Connecting again finds the host key that was just added.
	tr, err = traceTest(t, config.Remote{Host: "127.0.0.1", Port: port, User: "u"}, &scriptedPrompter{answers: []string{"pw"}})
	if err != nil || tr.HostKeyAdded {
		t.Errorf("second dial: added = %v, err = %v", tr.HostKeyAdded, err)
	}
}

func TestDialSavedPassword(t *testing.T) {
	isolateHome(t)
	port := startServer(t, nil, "pw")
	r := config.Remote{Host: "127.0.0.1", Port: port, User: "u"}
	p := &scriptedPrompter{saved: map[string]string{r.String(): "pw"}}
	tr, err := traceTest(t, r, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.prompts) != 0 || tr.Auth != "saved password" || tr.SavedRejected {
		t.Errorf("prompts = %q, trace = %+v", p.prompts, tr)
	}
}

// keyboardInteractive makes a server ask for the password only that way, in
// one round, then send a round without questions, as PAM does.
func keyboardInteractive(password string) func(*ssh.ServerConfig) {
	return func(cfg *ssh.ServerConfig) {
		cfg.PasswordCallback = nil
		cfg.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			a, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if a[0] != password {
				return nil, errors.New("wrong password")
			}
			_, err = ask("", "", nil, nil)
			return nil, err
		}
	}
}

func TestDialSavedPasswordRejected(t *testing.T) {
	for name, tweak := range map[string]func(*ssh.ServerConfig){
		"password":             nil,
		"keyboard-interactive": keyboardInteractive("new"),
		"both": func(cfg *ssh.ServerConfig) {
			pw := cfg.PasswordCallback
			keyboardInteractive("new")(cfg)
			cfg.PasswordCallback = pw
		},
		"disconnects at its limit": func(cfg *ssh.ServerConfig) { cfg.MaxAuthTries = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			isolateHome(t)
			port := startServerWith(t, nil, "new", tweak)
			r := config.Remote{Host: "127.0.0.1", Port: port, User: "u"}
			p := &scriptedPrompter{saved: map[string]string{r.String(): "old"}, answers: []string{"new"}}
			tr, err := traceTest(t, r, p)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.prompts) != 1 || !strings.Contains(p.prompts[0], "did not accept the saved password") {
				t.Errorf("prompts = %q", p.prompts)
			}
			if !tr.SavedRejected || !strings.HasPrefix(tr.Auth, "password") || tr.Failed != 0 {
				t.Errorf("trace = %+v", tr)
			}
		})
	}
}

func TestDialSavedPasswordKeyboardInteractive(t *testing.T) {
	isolateHome(t)
	port := startServerWith(t, nil, "", keyboardInteractive("pw"))
	r := config.Remote{Host: "127.0.0.1", Port: port, User: "u"}
	tr, err := traceTest(t, r, &scriptedPrompter{saved: map[string]string{r.String(): "pw"}})
	if err != nil || tr.Auth != "saved password (keyboard-interactive)" {
		t.Errorf("trace = %+v, err = %v", tr, err)
	}
}

func TestDialSavedAndTypedPasswordRejected(t *testing.T) {
	isolateHome(t)
	port := startServer(t, nil, "new")
	r := config.Remote{Host: "127.0.0.1", Port: port, User: "u"}

	p := &scriptedPrompter{saved: map[string]string{r.String(): "old"}, answers: []string{"wrong", "new"}}
	if err := dialTest(t, port, "", p); err == nil || len(p.prompts) != 1 {
		t.Errorf("err = %v, prompts = %q; the password is asked only once", err, p.prompts)
	}

	// Nobody can type one (no terminal): the error says why it was needed.
	p = &scriptedPrompter{saved: p.saved}
	if err := dialTest(t, port, "", p); err == nil || !strings.Contains(err.Error(), "did not accept the saved password") {
		t.Errorf("err = %v", err)
	}
}

func TestSavedPasswordKeptWhenConnectionDrops(t *testing.T) {
	isolateHome(t)
	port := startDroppingServer(t)
	r := config.Remote{Host: "127.0.0.1", Port: port, User: "u"}
	tr, err := traceTest(t, r, &scriptedPrompter{saved: map[string]string{r.String(): "pw"}})
	if err == nil || tr.SavedRejected {
		t.Errorf("trace = %+v, err = %v", tr, err)
	}
}

func TestAskPassword(t *testing.T) {
	home := isolateHome(t)
	keyPath, pub := encryptedKey(t, home, "s3cret")
	port := startServer(t, pub, "pw")
	r := config.Remote{Host: "127.0.0.1", Port: port, User: "u", IdentityFile: keyPath}

	// Neither the key nor the saved password is used, though both would work.
	p := &scriptedPrompter{saved: map[string]string{r.String(): "pw"}, answers: []string{"pw"}}
	if pw, err := AskPassword(t.Context(), r, p); pw != "pw" || err != nil {
		t.Errorf("got %q, %v", pw, err)
	}
	if len(p.prompts) != 1 || p.asked("password") != 1 {
		t.Errorf("prompts = %q", p.prompts)
	}

	p = &scriptedPrompter{answers: []string{"wrong"}}
	if pw, err := AskPassword(t.Context(), r, p); pw != "" || err == nil || !strings.Contains(err.Error(), "did not accept the password") {
		t.Errorf("wrong password: got %q, %v", pw, err)
	}

	r.Port = startServerWith(t, pub, "", func(cfg *ssh.ServerConfig) { cfg.PasswordCallback = nil })
	p = &scriptedPrompter{answers: []string{"pw"}}
	if _, err := AskPassword(t.Context(), r, p); err == nil || !strings.Contains(err.Error(), "does not allow logging in with a password") {
		t.Errorf("key-only server: %v", err)
	}
	if len(p.prompts) != 0 {
		t.Errorf("asked %q, though the server takes no password", p.prompts)
	}
}

func TestTraceKeyFile(t *testing.T) {
	home := isolateHome(t)
	keyPath, pub := encryptedKey(t, home, "s3cret")
	port := startServer(t, pub, "")
	tr, err := traceTest(t, config.Remote{Host: "127.0.0.1", Port: port, User: "u", IdentityFile: keyPath}, &scriptedPrompter{answers: []string{"s3cret"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "key file " + keyPath + " (ssh-ed25519 " + ssh.FingerprintSHA256(pub) + ")"; tr.Auth != want {
		t.Errorf("auth = %q, want %q", tr.Auth, want)
	}
}

func TestTraceSkippedKeyThenPassword(t *testing.T) {
	home := isolateHome(t)
	keyPath, pub := encryptedKey(t, home, "s3cret")
	port := startServer(t, pub, "pw")
	tr, err := traceTest(t, config.Remote{Host: "127.0.0.1", Port: port, User: "u", IdentityFile: keyPath}, &scriptedPrompter{answers: []string{"", "pw"}})
	if err != nil || tr.Failed != 0 || tr.Auth != "password" {
		t.Errorf("trace = %+v, err = %v", tr, err)
	}
}

// decliningPrompter does not trust any host key.
type decliningPrompter struct{ scriptedPrompter }

func (*decliningPrompter) Confirm(string) (bool, error) { return false, nil }

func TestTraceFailedStage(t *testing.T) {
	isolateHome(t)
	port := startServer(t, nil, "pw")
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	closed.Close()

	tests := []struct {
		name string
		r    config.Remote
		p    Prompter
		want Stage
	}{
		{"resolve", config.Remote{Host: "camback-doctor-test.invalid", Port: port, User: "u"}, &scriptedPrompter{}, StageResolve},
		{"connect", config.Remote{Host: "127.0.0.1", Port: closedPort, User: "u"}, &scriptedPrompter{}, StageConnect},
		{"host key", config.Remote{Host: "127.0.0.1", Port: port, User: "u"}, &decliningPrompter{}, StageHostKey},
		{"auth", config.Remote{Host: "127.0.0.1", Port: port, User: "u"}, &scriptedPrompter{answers: []string{"wrong"}}, StageAuth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, err := traceTest(t, tt.r, tt.p)
			if err == nil || tr.Failed != tt.want {
				t.Errorf("failed = %d, want %d (err = %v)", tr.Failed, tt.want, err)
			}
		})
	}
}

// errPromptTest stands in for the CLI's "stdin is not a terminal".
var errPromptTest = errors.New("no terminal")

type failingConfirm struct{ scriptedPrompter }

func (*failingConfirm) Confirm(string) (bool, error) { return false, errPromptTest }

func TestTraceHostKeyPromptErrorIsKept(t *testing.T) {
	isolateHome(t)
	port := startServer(t, nil, "pw")
	tr, err := traceTest(t, config.Remote{Host: "127.0.0.1", Port: port, User: "u"}, &failingConfirm{})
	if !errors.Is(err, errPromptTest) || tr.Failed != StageHostKey {
		t.Errorf("err = %v, failed = %d; doctor needs the prompt's error to suggest a terminal", err, tr.Failed)
	}
}

// startDroppingServer runs an SSH server that closes the connection after
// the key exchange, before answering any login, as a NAS that blocks the
// client's address does.
func startDroppingServer(t *testing.T) int {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			cfg := &ssh.ServerConfig{
				PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, errors.New("no") },
				// Called after the key exchange, at the first login request.
				BannerCallback: func(ssh.ConnMetadata) string { conn.Close(); return "" },
			}
			cfg.AddHostKey(hostSigner)
			go ssh.NewServerConn(conn, cfg)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestTraceDroppedBeforeLogin(t *testing.T) {
	isolateHome(t)
	port := startDroppingServer(t)
	p := &scriptedPrompter{answers: []string{"pw"}}
	tr, err := traceTest(t, config.Remote{Host: "127.0.0.1", Port: port, User: "u"}, p)
	if err == nil || tr.Failed != StageAuthStart || tr.HostKey == nil {
		t.Errorf("failed = %d, want %d (err = %v)", tr.Failed, StageAuthStart, err)
	}
	if len(p.prompts) != 0 {
		t.Errorf("asked %q, though no login was tried", p.prompts)
	}
}

func TestTraceLoginRejected(t *testing.T) {
	home := isolateHome(t)
	keyPath, _ := encryptedKey(t, home, "s3cret")
	_, other := encryptedKey(t, t.TempDir(), "x")
	port := startServer(t, other, "pw")
	// The server does not accept the key, and the password prompt fails:
	// a login was tried, unlike when the server drops the connection.
	tr, err := traceTest(t, config.Remote{Host: "127.0.0.1", Port: port, User: "u", IdentityFile: keyPath}, &scriptedPrompter{})
	if err == nil || tr.Failed != StageAuth {
		t.Errorf("failed = %d, want %d (err = %v)", tr.Failed, StageAuth, err)
	}
}
