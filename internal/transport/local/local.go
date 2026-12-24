// Package local implements transport.Transport on a folder of this PC: a
// shared folder the OS has mounted (SMB), an external disk or any other
// folder.
//
// A transport.Path is relative to that folder, the root: "/GR3x" is the
// folder GR3x in it, on every OS.
package local

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/TatsuyaOGth/camback/internal/config"
	"github.com/TatsuyaOGth/camback/internal/transport"
)

// Client gives access to the files below a root folder.
//
// It goes through os.Root, which keeps the folder open: nothing outside it
// is ever touched, and if the share is unmounted during a run, writes fail
// instead of landing in a new folder at the mount point.
type Client struct {
	root *os.Root
}

var _ transport.Transport = (*Client)(nil)

// Open opens the root folder. It must exist: when it does not, the share or
// disk is most likely not mounted, and creating it would back up to this
// PC's own disk.
func Open(root string) (*Client, error) {
	dir, err := config.ExpandHome(root)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("root %s is not an absolute path on this OS", root)
	}
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("root %s does not exist; is the shared folder or disk mounted?", dir)
	}
	if err != nil {
		return nil, fmt.Errorf("root: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("root %s is not a folder", dir)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("root: %w", err)
	}
	return &Client{root: r}, nil
}

// OSPath is where p is on this PC, given the root in the config.
func OSPath(root string, p transport.Path) string {
	if dir, err := config.ExpandHome(root); err == nil {
		root = dir
	}
	return filepath.Join(root, rel(p))
}

// rel turns p into the path relative to the root that os.Root expects.
func rel(p transport.Path) string {
	s := strings.TrimPrefix(path.Clean("/"+string(p)), "/")
	if s == "" {
		return "."
	}
	return filepath.FromSlash(s)
}

func toInfo(fi fs.FileInfo) transport.FileInfo {
	return transport.FileInfo{Name: fi.Name(), Size: fi.Size(), ModTime: fi.ModTime(), IsDir: fi.IsDir(), Mode: fi.Mode().Perm()}
}

func (c *Client) Stat(p transport.Path) (transport.FileInfo, error) {
	fi, err := c.root.Stat(rel(p))
	if err != nil {
		return transport.FileInfo{}, err
	}
	return toInfo(fi), nil
}

func (c *Client) ReadDir(p transport.Path) ([]transport.FileInfo, error) {
	d, err := c.root.Open(rel(p))
	if err != nil {
		return nil, err
	}
	defer d.Close()
	list, err := d.Readdir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]transport.FileInfo, len(list))
	for i, fi := range list {
		out[i] = toInfo(fi)
	}
	return out, nil
}

func (c *Client) MkdirAll(p transport.Path) error { return c.root.MkdirAll(rel(p), 0o777) }

func (c *Client) Mkdir(p transport.Path) error { return c.root.Mkdir(rel(p), 0o777) }

// syncedFile is on the disk (or the file server) once Close succeeds, not
// only in this PC's memory: the disk may be unplugged right after a run.
type syncedFile struct{ *os.File }

func (f syncedFile) Close() error {
	err := f.File.Sync()
	if errors.Is(err, errors.ErrUnsupported) || isInvalid(err) {
		err = nil // the file system has no fsync
	}
	if cerr := f.File.Close(); err == nil {
		err = cerr
	}
	return err
}

func (c *Client) Create(p transport.Path) (io.WriteCloser, error) {
	f, err := c.root.Create(rel(p))
	if err != nil {
		return nil, err
	}
	return syncedFile{f}, nil
}

func (c *Client) Open(p transport.Path) (io.ReadCloser, error) {
	f, err := c.root.Open(rel(p))
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (c *Client) Chtimes(p transport.Path, mtime time.Time) error {
	return c.root.Chtimes(rel(p), mtime, mtime)
}

func (c *Client) Chmod(p transport.Path, mode fs.FileMode) error {
	return c.root.Chmod(rel(p), mode)
}

// errNoExclusiveRename means the file system cannot rename without
// replacing.
var errNoExclusiveRename = errors.New("exclusive rename not supported")

// Rename never replaces an existing file. os.Rename does on POSIX systems,
// so this asks the OS for a rename that fails when the target exists, and
// uses renameClaimed where the file system does not offer one.
func (c *Client) Rename(from, to transport.Path) error {
	err := c.renameExclusive(rel(from), rel(to))
	if errors.Is(err, errNoExclusiveRename) {
		return c.renameClaimed(rel(from), rel(to))
	}
	return err
}

// renameClaimed first creates an empty file under the new name, which fails
// if there is one already, and then replaces that empty file.
func (c *Client) renameClaimed(from, to string) error {
	f, err := c.root.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	if err = f.Close(); err == nil {
		err = c.root.Rename(from, to)
	}
	if err != nil {
		// Only the empty claim: the rename may have happened all the same
		// (a reply lost on the network).
		if fi, serr := c.root.Lstat(to); serr == nil && fi.Mode().IsRegular() && fi.Size() == 0 {
			c.root.Remove(to)
		}
	}
	return err
}

func (c *Client) Remove(p transport.Path) error { return c.root.Remove(rel(p)) }

// SHA256 is not supported: there is no other computer to hash the file, so
// callers read it back.
func (c *Client) SHA256(transport.Path) (string, error) { return "", transport.ErrUnsupported }

func (c *Client) Close() error { return c.root.Close() }
