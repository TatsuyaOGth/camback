package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TatsuyaOGth/camback/internal/config"
	"github.com/TatsuyaOGth/camback/internal/execute"
	"github.com/TatsuyaOGth/camback/internal/plan"
	"github.com/TatsuyaOGth/camback/internal/source"
	"github.com/TatsuyaOGth/camback/internal/transport"
)

func open(t *testing.T) (*Client, string) {
	t.Helper()
	dir := t.TempDir()
	c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, dir
}

func write(t *testing.T, c *Client, p transport.Path, data string) {
	t.Helper()
	w, err := c.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, c *Client, p transport.Path) string {
	t.Helper()
	r, err := c.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOpenRoot(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "share")
	if _, err := Open(missing); err == nil || !strings.Contains(err.Error(), "mounted?") {
		t.Errorf("missing root: %v", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the missing root was created")
	}
	file := filepath.Join(dir, "file")
	os.WriteFile(file, nil, 0o644)
	if _, err := Open(file); err == nil || !strings.Contains(err.Error(), "not a folder") {
		t.Errorf("file as root: %v", err)
	}
	other := `\\nas\photo` // a root for the other OS
	if runtime.GOOS == "windows" {
		other = "/Volumes/photo"
	}
	if _, err := Open(other); err == nil || !strings.Contains(err.Error(), "not an absolute path on this OS") {
		t.Errorf("root of another OS: %v", err)
	}
}

func TestFiles(t *testing.T) {
	c, dir := open(t)
	if _, err := c.Stat("/a"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat of a missing file: %v", err)
	}
	if _, err := c.ReadDir("/a"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadDir of a missing folder: %v", err)
	}
	if err := c.MkdirAll("/"); err != nil {
		t.Errorf("MkdirAll(/): %v", err)
	}
	if err := c.MkdirAll("/a/b"); err != nil {
		t.Fatal(err)
	}
	if err := c.Mkdir("/a"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Mkdir of an existing folder: %v", err)
	}
	write(t, c, "/a/b/x.txt", "hello")
	if b, _ := os.ReadFile(filepath.Join(dir, "a", "b", "x.txt")); string(b) != "hello" {
		t.Errorf("file on disk: %q", b)
	}
	mtime := time.Date(2026, 10, 16, 0, 26, 27, 0, time.UTC)
	if err := c.Chtimes("/a/b/x.txt", mtime); err != nil {
		t.Fatal(err)
	}
	list, err := c.ReadDir("/a/b")
	if err != nil || len(list) != 1 {
		t.Fatalf("ReadDir: %v, %v", list, err)
	}
	if fi := list[0]; fi.Name != "x.txt" || fi.Size != 5 || fi.IsDir || !fi.ModTime.Equal(mtime) {
		t.Errorf("info = %+v", fi)
	}
	if list, err := c.ReadDir("/"); err != nil || len(list) != 1 || !list[0].IsDir {
		t.Errorf("ReadDir(/) = %v, %v", list, err)
	}
	if _, err := c.SHA256("/a/b/x.txt"); !errors.Is(err, transport.ErrUnsupported) {
		t.Errorf("SHA256: %v", err)
	}
	if err := c.Remove("/a/b/x.txt"); err != nil {
		t.Fatal(err)
	}
}

func TestStaysBelowRoot(t *testing.T) {
	c, dir := open(t)
	write(t, c, "/../../x", "in the root")
	if _, err := os.Stat(filepath.Join(dir, "x")); err != nil {
		t.Errorf(`"/../../x" is not in the root: %v`, err)
	}
}

// Both ways to rename must refuse to replace a file, also when several
// goroutines race for one name.
func TestRename(t *testing.T) {
	ways := map[string]func(c *Client, from, to transport.Path) error{
		"rename":  (*Client).Rename,
		"claimed": func(c *Client, from, to transport.Path) error { return c.renameClaimed(rel(from), rel(to)) },
	}
	for name, rename := range ways {
		t.Run(name, func(t *testing.T) {
			c, _ := open(t)
			c.MkdirAll("/d")
			write(t, c, "/d/new", "new")
			write(t, c, "/d/old", "old")
			if err := rename(c, "/d/new", "/d/old"); !errors.Is(err, fs.ErrExist) {
				t.Errorf("onto an existing file: %v", err)
			}
			if got := read(t, c, "/d/old"); got != "old" {
				t.Errorf("existing file replaced: %q", got)
			}
			if err := rename(c, "/d/new", "/d/moved"); err != nil {
				t.Fatal(err)
			}
			if got := read(t, c, "/d/moved"); got != "new" {
				t.Errorf("moved file: %q", got)
			}
			if err := rename(c, "/d/missing", "/d/y"); err == nil {
				t.Error("renaming a missing file worked")
			}
			if list, _ := c.ReadDir("/d"); len(list) != 2 {
				t.Errorf("files left behind: %v", list)
			}

			const n = 8
			for i := range n {
				write(t, c, transport.Path("/d/race"+string(rune('0'+i))), string(rune('0'+i)))
			}
			var wg sync.WaitGroup
			errs := make([]error, n)
			for i := range n {
				wg.Go(func() { errs[i] = rename(c, transport.Path("/d/race"+string(rune('0'+i))), "/d/winner") })
			}
			wg.Wait()
			won := ""
			for i, err := range errs {
				if err == nil {
					won += string(rune('0' + i))
				}
			}
			if len(won) != 1 || read(t, c, "/d/winner") != won {
				t.Errorf("winners %q, content %q", won, read(t, c, "/d/winner"))
			}
		})
	}
}

// A whole transfer: plan, copy, verify by reading back, and plan again.
func TestTransfer(t *testing.T) {
	c, dir := open(t)
	card := t.TempDir()
	os.MkdirAll(filepath.Join(card, "DCIM", "100"), 0o755)
	photo := filepath.Join(card, "DCIM", "100", "R0001.DNG")
	os.WriteFile(photo, []byte("raw"), 0o644)
	mtime := time.Date(2026, 10, 16, 0, 26, 27, 0, time.UTC)
	os.Chtimes(photo, mtime, mtime)
	files, err := source.Scan(card, nil)
	if err != nil {
		t.Fatal(err)
	}
	build := func() *plan.Plan {
		t.Helper()
		p, err := plan.Build(context.Background(), c, "/GR3x", files, plan.Options{IsMedia: func(string) bool { return true }})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	res, err := execute.Run(context.Background(), c, build(), execute.Options{
		Verify: config.VerifyHash, Jobs: 2, Warn: func(s string) { t.Error("warning:", s) }})
	if err != nil || res.Files != 1 || res.VerifyMethod != "read-back" {
		t.Fatalf("%+v, %v", res, err)
	}
	fi, err := os.Stat(filepath.Join(dir, "GR3x", "DCIM", "100", "R0001.DNG"))
	if err != nil || !fi.ModTime().Equal(mtime) {
		t.Fatalf("copied file: %v, %v", fi, err)
	}
	if n, _ := build().Count(plan.Same); n != 1 {
		t.Error("the copied file is not recognised")
	}
	if list, _ := c.ReadDir("/GR3x"); len(list) != 1 {
		t.Errorf("probe files left behind: %v", list)
	}
}
