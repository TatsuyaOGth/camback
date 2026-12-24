package local

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func isInvalid(error) bool { return false }

// renameExclusive uses MoveFileEx, which refuses to replace a file unless
// MOVEFILE_REPLACE_EXISTING is given. (os.Rename gives it.)
func (c *Client) renameExclusive(from, to string) error {
	f, err := windows.UTF16PtrFromString(filepath.Join(c.root.Name(), from))
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(filepath.Join(c.root.Name(), to))
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(f, t, 0); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
