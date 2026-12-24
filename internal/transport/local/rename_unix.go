//go:build darwin || linux

package local

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// isInvalid reports whether err is how some file systems say "not
// supported".
func isInvalid(err error) bool { return errors.Is(err, unix.EINVAL) }

func (c *Client) renameExclusive(from, to string) error {
	fromDir, err := c.root.Open(filepath.Dir(from))
	if err != nil {
		return err
	}
	defer fromDir.Close()
	toDir, err := c.root.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer toDir.Close()

	for {
		err = renameatExclusive(int(fromDir.Fd()), filepath.Base(from), int(toDir.Fd()), filepath.Base(to))
		if err != unix.EINTR {
			break
		}
	}
	switch {
	case err == nil:
		return nil
	case isInvalid(err), errors.Is(err, errors.ErrUnsupported):
		return errNoExclusiveRename
	}
	return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
}
