package transfer

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// ResumeCommand, run by a real curl against a real server.

// cutter passes left bytes of an answer on and then fails, as a connection
// that breaks within a write does. Unwrap gives Flush and deadlines.
type cutter struct {
	http.ResponseWriter
	left int
}

func (c *cutter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *cutter) Write(p []byte) (int, error) {
	if len(p) < c.left {
		c.left -= len(p)
		return c.ResponseWriter.Write(p)
	}
	n, _ := c.ResponseWriter.Write(p[:c.left])
	c.left = 0
	return n, errors.New("gone")
}

func TestCurlResume(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	const size, name = 320000, "-it's $(touch pwned) [1-3] отчёт.bin"
	data := generated(size)

	var r *Registry
	var cut atomic.Int64 // cuts the next answer after that many bytes
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if n := cut.Swap(0); n > 0 {
			w = &cutter{w, int(n)}
		}
		r.ServeHTTP(w, q)
	}))
	r, err := New(Config{BaseURL: srv.URL + "/files"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); srv.Close() })

	link := func() Link {
		t.Helper()
		l, err := r.Download(Grant{}, download(data))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	sh := func(dir, script string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "sh", "-c", script) //nolint:gosec // the script is what is under test
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	read := func(dir string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // a test directory
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	resume := func(dir string, l Link) {
		t.Helper()
		if out, err := sh(dir, ResumeCommand(l, name)); err != nil {
			t.Fatalf("resume: %v: %s", err, out)
		}
		if !bytes.Equal(read(dir), data) {
			t.Fatalf("resume: the file differs, %d bytes", len(read(dir)))
		}
		if all := names(t, dir); len(all) != 1 {
			t.Fatalf("files %q", all)
		}
	}
	// broken downloads the first n bytes of l. With all of them curl sees no
	// break, the server still does.
	broken := func(l Link, n int) string {
		t.Helper()
		dir := t.TempDir()
		cut.Store(int64(n))
		if out, err := sh(dir, DownloadCommand(l, name)); (err == nil) != (n == size) {
			t.Fatalf("download cut at %d: %v %s", n, err, out)
		}
		if got := len(read(dir)); got != n {
			t.Fatalf("%d bytes on disk, want %d", got, n)
		}
		return dir
	}
	usedUp := func(dir string, l Link) {
		t.Helper()
		before := read(dir)
		out, err := sh(dir, ResumeCommand(l, name))
		if err == nil || !strings.Contains(out, "404") {
			t.Errorf("used up: %v %s", err, out)
		}
		if !bytes.Equal(read(dir), before) {
			t.Error("used up: the file changed")
		}
	}

	// A break within a chunk: the disk has more than the whole chunks.
	l := link()
	dir := broken(l, 150000)
	resume(dir, l)
	usedUp(dir, l)

	// Less on disk than was sent.
	l = link()
	dir = broken(l, 150000)
	if err := os.Truncate(filepath.Join(dir, name), 1000); err != nil {
		t.Fatal(err)
	}
	resume(dir, l)

	// No file: the whole of it.
	resume(t.TempDir(), link())

	// All on disk, but the server counts a break: curl takes the 416 for done.
	l = link()
	resume(broken(l, size), l)

	// Another file of that name, longer than what was sent: curl succeeds and
	// writes nothing, and the link stays.
	l = link()
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("another file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := sh(dir, ResumeCommand(l, name)); err != nil || string(read(dir)) != "another file" {
		t.Errorf("another file: %v %s", err, out)
	}
	resume(t.TempDir(), l)
}
