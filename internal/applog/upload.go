package applog

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/TatsuyaOGth/camback/internal/execute"
	"github.com/TatsuyaOGth/camback/internal/transport"
)

// ErrExists means the NAS already has a file with the log's name.
var ErrExists = errors.New("already exists")

// Upload copies the closed log file at local to dest on the NAS, the same
// way files from the card are saved: under a temporary name first, then
// renamed, so a partial log never carries the final name and no file is
// ever replaced. The folders it creates get dirMode, the file fileMode (0
// leaves them to the server).
func Upload(t transport.Transport, local string, dest transport.Path, fileMode, dirMode fs.FileMode) (err error) {
	src, err := os.Open(local)
	if err != nil {
		return err
	}
	defer src.Close()

	if err := execute.MkdirAll(t, dest.Dir(), dirMode); err != nil {
		return fmt.Errorf("mkdir %s: %w", dest.Dir(), err)
	}
	// A name of its own for each attempt: two runs can send the same unsent
	// log at once, and must not write to one temporary file.
	b := make([]byte, 4)
	rand.Read(b)
	tmp := dest.Dir().Join("." + dest.Base() + "-" + hex.EncodeToString(b) + execute.TempSuffix)
	w, err := t.Create(tmp)
	if err != nil {
		return fmt.Errorf("create %s: %w", tmp, err)
	}
	defer func() {
		if err != nil {
			t.Remove(tmp) // best effort
		}
	}()
	n, err := io.Copy(w, src)
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	fi, err := t.Stat(tmp)
	if err != nil {
		return fmt.Errorf("stat %s: %w", tmp, err)
	}
	if fi.Size != n {
		return fmt.Errorf("%s has %d bytes, expected %d", tmp, fi.Size, n)
	}
	if fileMode != 0 {
		if err := execute.SetMode(t, tmp, fileMode); err != nil {
			return err
		}
	}
	if err := t.Rename(tmp, dest); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s %w", dest, ErrExists)
		}
		return fmt.Errorf("rename to %s: %w", dest, err)
	}
	return nil
}
