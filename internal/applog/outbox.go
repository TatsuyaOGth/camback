package applog

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/TatsuyaOGth/camback/internal/transport"
)

// OutboxDir returns the per-OS folder of the outbox, in the cache directory.
func OutboxDir() (string, error) {
	d, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "camback", "log-outbox"), nil
}

// Outbox remembers the logs that could not be copied to a remote's log_dir,
// so that a later run can send them. It is a folder with one small file per
// log, not one list: runs at the same time (two cards) never overwrite each
// other's entries.
type Outbox struct{ Dir string }

// Pending is one unsent log.
type Pending struct {
	Remote string `json:"remote"` // the remote's name in the config
	Local  string `json:"local"`  // the log on this PC
	// Rel is the path below log_dir. log_dir itself is not kept: if it
	// changed in the config since, the log goes to the new one.
	Rel string `json:"rel"`

	file string // the entry in the outbox
}

// Add records that l still has to be sent to remote.
func (o Outbox) Add(l *Log, remote string) error {
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(Pending{Remote: remote, Local: l.Path, Rel: l.remoteRel()})
	if err != nil {
		return err
	}
	// Through a temporary file, so that List never sees half an entry.
	tmp, err := os.CreateTemp(o.Dir, ".entry-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(o.Dir, filepath.Base(l.Path)+".json"))
}

// List returns the unsent logs of remote, oldest first. Entries whose log
// was deleted from this PC, and unreadable ones, are dropped from the outbox.
func (o Outbox) List(remote string) ([]Pending, error) {
	entries, err := os.ReadDir(o.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Pending
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		file := filepath.Join(o.Dir, e.Name())
		data, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue // another run has just sent it
		}
		if err != nil {
			return nil, err
		}
		var p Pending
		if json.Unmarshal(data, &p) != nil {
			os.Remove(file) // damaged (power loss?): it can never be sent
			continue
		}
		if p.Remote != remote {
			continue
		}
		if _, err := os.Stat(p.Local); errors.Is(err, fs.ErrNotExist) {
			os.Remove(file)
			continue
		}
		p.file = file
		out = append(out, p)
	}
	// The names start with the time of the run.
	sort.Slice(out, func(i, j int) bool { return out[i].Rel < out[j].Rel })
	return out, nil
}

// Send copies p to logDir with Upload and drops it from the outbox. A log
// that is already there counts as sent: only complete logs get the final
// name, so an earlier copy did finish.
func (o Outbox) Send(t transport.Transport, p Pending, logDir string, fileMode, dirMode fs.FileMode) error {
	dest := transport.Path(logDir).Join(p.Rel)
	_, err := t.Stat(dest)
	if errors.Is(err, fs.ErrNotExist) {
		err = Upload(t, p.Local, dest, fileMode, dirMode)
	}
	if err != nil && !errors.Is(err, ErrExists) {
		return err
	}
	if err := os.Remove(p.file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
