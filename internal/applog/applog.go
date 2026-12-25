// Package applog writes one JSON Lines log file per run to the OS log
// directory on this PC, and can copy it to the NAS (remote.log_dir) so that
// the runs of every PC can be read in one place.
package applog

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/TatsuyaOGth/camback/internal/transport"
)

// Dir returns the per-OS log directory.
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Logs", "camback"), nil
	case "windows":
		if d := os.Getenv("LocalAppData"); d != "" {
			return filepath.Join(d, "camback", "logs"), nil
		}
		return filepath.Join(home, "AppData", "Local", "camback", "logs"), nil
	default:
		if d := os.Getenv("XDG_STATE_HOME"); d != "" {
			return filepath.Join(d, "camback"), nil
		}
		return filepath.Join(home, ".local", "state", "camback"), nil
	}
}

// Log is one run's log file.
type Log struct {
	*slog.Logger
	ID    string    // run id, in every record and in the file name
	Path  string    // the file on this PC
	Start time.Time // when the run started (local time)
	Host  string    // this PC's name as it appears in ID
	f     *os.File
}

// Open creates a new log file named after the time, this PC and a random
// suffix, so that the logs of several PCs can share a folder on the NAS.
// Every record carries the run id.
func Open() (*Log, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	b := make([]byte, 3)
	rand.Read(b)
	now := time.Now()
	host := Hostname()
	id := now.Format("20060102-150405") + "-" + host + "-" + hex.EncodeToString(b)
	path := filepath.Join(dir, "camback-"+id+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &Log{
		Logger: slog.New(slog.NewJSONHandler(f, nil)).With("run", id),
		ID:     id,
		Path:   path,
		Start:  now,
		Host:   host,
		f:      f,
	}, nil
}

// Close closes the file. Calling it again does nothing.
func (l *Log) Close() error {
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// RemotePath is where the log goes under logDir on the NAS: a folder per
// year, so that no folder grows without end.
func (l *Log) RemotePath(logDir string) transport.Path {
	return transport.Path(logDir).Join(l.remoteRel())
}

// remoteRel is the log's path below log_dir.
func (l *Log) remoteRel() string { return l.Start.Format("2006") + "/" + filepath.Base(l.Path) }

// maxHostLen keeps file names short; a host name is rarely longer.
const maxHostLen = 32

// Hostname returns this PC's name, cut at the first dot ("MacBook.local"
// gives "MacBook") and limited to letters, digits, "-" and "_", so that it
// is safe in a file name on every OS and NAS. It is "unknown" if the OS
// does not tell.
func Hostname() string {
	h, _ := os.Hostname()
	return sanitizeHost(h)
}

func sanitizeHost(h string) string {
	if i := strings.IndexByte(h, '.'); i >= 0 {
		h = h[:i]
	}
	var sb strings.Builder
	for _, r := range h {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			sb.WriteRune(r)
		default:
			sb.WriteByte('-')
		}
	}
	s := sb.String() // ASCII only, so it can be cut anywhere
	if len(s) > maxHostLen {
		s = s[:maxHostLen]
	}
	s = strings.Trim(s, "-")
	if s == "" {
		return "unknown"
	}
	return s
}
