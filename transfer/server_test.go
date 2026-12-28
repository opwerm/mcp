package transfer

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Tests over real connections: what a recorder cannot show.

type memSink struct {
	bytes.Buffer
	done chan string // "commit" or "abort"
	data chan []byte
}

func (m *memSink) Commit(context.Context) (string, error) {
	m.data <- m.Bytes()
	m.done <- "commit"
	return "ok", nil
}
func (m *memSink) Abort() { m.done <- "abort" }

type sinks struct {
	done chan string
	data chan []byte
}

func newSinks() sinks { return sinks{make(chan string, 16), make(chan []byte, 16)} }

func (s sinks) upload(limit int64) Upload {
	return Upload{Limit: limit, Create: func(context.Context) (Sink, error) {
		return &memSink{done: s.done, data: s.data}, nil
	}}
}

func (s sinks) next(t *testing.T) string {
	t.Helper()
	select {
	case v := <-s.done:
		return v
	case <-time.After(20 * time.Second):
		t.Fatal("the sink was not ended")
		return ""
	}
}

func served(t *testing.T) (*Registry, chan Event) {
	t.Helper()
	ev := make(chan Event, 64)
	var r *Registry
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { r.ServeHTTP(w, q) }))
	r, err := New(Config{BaseURL: srv.URL + "/files", Audit: func(e Event) {
		if e.Type == Used {
			ev <- e
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); srv.Close() })
	return r, ev
}

func generated(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i>>11)
	}
	return b
}

func download(data []byte) Download {
	return Download{Name: "big.bin", Size: int64(len(data)), Open: func(_ context.Context, off int64) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data[off:])), nil
	}}
}

// raw sends one request by hand, so that the test can break it off.
func raw(t *testing.T, link, head string) net.Conn {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal("bad link")
	}
	c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	method, rest, _ := strings.Cut(head, "\n")
	_, err = fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: %s\r\n%s", method, u.Path, u.Host,
		strings.ReplaceAll(rest, "\n", "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func fetch(t *testing.T, method, link string, body io.Reader, header ...string) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, link, body)
	if err != nil {
		t.Fatal("bad request")
	}
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal("the request failed")
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, b, res.Header
}

func TestClientBreaksAndGoesOn(t *testing.T) {
	r, ev := served(t)
	data := generated(48 << 20) // more than the buffers of a connection
	l, err := r.Download(Grant{}, download(data))
	if err != nil {
		t.Fatal(err)
	}
	c := raw(t, l.URL(), "GET\n\n")
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	first := make([]byte, 1<<20)
	if _, err := io.ReadFull(res.Body, first); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if e := <-ev; e.Whole || e.Reason != ReasonBroken || e.Bytes >= int64(len(data)) {
		t.Fatalf("after the break: %+v", e)
	}
	status, rest, _ := fetch(t, http.MethodGet, l.URL(), nil, "Range", "bytes=1048576-")
	if status != http.StatusPartialContent || !bytes.Equal(append(first, rest...), data) {
		t.Fatalf("status %d, %d bytes", status, len(rest))
	}
	if e := <-ev; !e.Whole {
		t.Fatalf("%+v", e)
	}
}

func TestSenderBreaks(t *testing.T) {
	r, ev := served(t)
	s := newSinks()
	l, err := r.Upload(Grant{}, s.upload(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	// A whole file that breaks is dropped.
	c := raw(t, l.URL(), "PUT\nContent-Length: 10\n\nabc")
	_ = c.(*net.TCPConn).CloseWrite()
	if e := <-ev; e.Reason != ReasonBroken || s.next(t) != "abort" {
		t.Fatalf("%+v", e)
	}
	// So is a chunked one that never says it ended.
	c = raw(t, l.URL(), "PUT\nTransfer-Encoding: chunked\n\n3\nabc\n")
	_ = c.(*net.TCPConn).CloseWrite()
	if e := <-ev; e.Reason != ReasonBroken || s.next(t) != "abort" {
		t.Fatalf("%+v", e)
	}
	// A part that breaks keeps what came.
	c = raw(t, l.URL(), "PUT\nContent-Length: 6\nContent-Range: bytes 0-5/8\n\nabc")
	_ = c.(*net.TCPConn).CloseWrite()
	if e := <-ev; e.Reason != ReasonBroken || e.Bytes != 3 {
		t.Fatalf("%+v", e)
	}
	status, _, _ := fetch(t, http.MethodPut, l.URL(), strings.NewReader("defgh"), "Content-Range", "bytes 3-7/8")
	if status != http.StatusCreated || s.next(t) != "commit" || string(<-s.data) != "abcdefgh" {
		t.Fatalf("status %d", status)
	}
}

// A transfer that stops is cut; one that only takes long is not.
func TestStall(t *testing.T) {
	r, ev := served(t)
	r.stall = 500 * time.Millisecond
	s := newSinks()
	l, err := r.Upload(Grant{}, s.upload(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	raw(t, l.URL(), "PUT\nContent-Length: 10\n\nabc")
	if s.next(t) != "abort" {
		t.Fatal("committed")
	}
	if e := <-ev; e.Reason != ReasonBroken {
		t.Fatalf("%+v", e)
	}

	body, send := io.Pipe()
	go func() {
		for range 6 { // longer in all than the stall time
			time.Sleep(150 * time.Millisecond)
			_, _ = send.Write(generated(chunk))
		}
		_ = send.Close()
	}()
	status, _, _ := fetch(t, http.MethodPut, l.URL(), body)
	if status != http.StatusCreated || s.next(t) != "commit" {
		t.Fatalf("status %d", status)
	}
	<-ev

	d, err := r.Download(Grant{}, download(generated(48<<20)))
	if err != nil {
		t.Fatal(err)
	}
	raw(t, d.URL(), "GET\n\n") // and reads nothing
	select {
	case e := <-ev:
		if e.Whole || e.Reason != ReasonBroken {
			t.Fatalf("%+v", e)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a reader that stopped was not cut")
	}
}

func TestCloseCuts(t *testing.T) {
	r, ev := served(t)
	s := newSinks()
	up, err := r.Upload(Grant{}, s.upload(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	down, err := r.Download(Grant{}, download(generated(48<<20)))
	if err != nil {
		t.Fatal(err)
	}
	raw(t, up.URL(), "PUT\nContent-Length: 200000\n\n"+strings.Repeat("a", 100000))
	raw(t, down.URL(), "GET\n\n")
	time.Sleep(300 * time.Millisecond) // both are now waiting for the client

	closed := make(chan struct{})
	go func() { r.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("Close waits for a client")
	}
	// Close returns only after the sink was aborted.
	select {
	case v := <-s.done:
		if v != "abort" {
			t.Fatal(v)
		}
	default:
		t.Fatal("no abort before Close returned")
	}
	for range 2 {
		if e := <-ev; e.Whole || e.Reason != ReasonClosed {
			t.Errorf("%+v", e)
		}
	}
}

// The last end cuts what still runs, long before the stall time would.
func TestLastEndCuts(t *testing.T) {
	r, ev := served(t)
	r.overrun = time.Second
	s := newSinks()
	g := Grant{TTL: time.Second}
	big := download(generated(48 << 20)) // takes a while: before the links
	up, err := r.Upload(g, s.upload(1<<30))
	if err != nil {
		t.Fatal(err)
	}
	down, err := r.Download(g, big)
	if err != nil {
		t.Fatal(err)
	}
	raw(t, down.URL(), "GET\n\n") // and reads nothing
	// An upload that never stops moving.
	c := raw(t, up.URL(), "PUT\nContent-Length: 100000000\n\n")
	go func() {
		for {
			if _, err := c.Write(generated(chunk)); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	for range 2 {
		select {
		case e := <-ev:
			if after := time.Since(e.End); after < r.overrun {
				t.Errorf("%s cut %s after the end", e.Direction, after)
			}
			if e.Whole || e.Reason != ReasonExpired {
				t.Errorf("%+v", e)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("not cut at the last end")
		}
	}
	if s.next(t) != "abort" {
		t.Error("committed")
	}
}

// Close also cuts a request whose link has ended and left the registry.
func TestCloseCutsPastTheEnd(t *testing.T) {
	r, ev := served(t)
	d, err := r.Download(Grant{TTL: 200 * time.Millisecond}, download(generated(48<<20)))
	if err != nil {
		t.Fatal(err)
	}
	raw(t, d.URL(), "GET\n\n")
	time.Sleep(500 * time.Millisecond)
	closed := make(chan struct{})
	go func() { r.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("Close waits for a client")
	}
	if e := <-ev; e.Reason != ReasonClosed {
		t.Errorf("%+v", e)
	}
}

// The command lines, run by a real curl against a real server.
func TestCurl(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	r, _ := served(t)
	s := newSinks()
	dir := t.TempDir()
	const name = `-it's $(touch pwned) "x" [1-3] {a,b} отчёт.bin`
	data := generated(300000)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	sh := func(script string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "sh", "-c", script)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	sum := sha256.Sum256(data)
	for _, part := range []int64{PartSize, 100000, 7 << 14} {
		u := s.upload(1 << 20)
		u.SHA256, u.Size = hex.EncodeToString(sum[:]), int64(len(data))
		l, err := r.Upload(Grant{}, u)
		if err != nil {
			t.Fatal(err)
		}
		sh(uploadCommand(l.URL(), name, int64(len(data)), part))
		if s.next(t) != "commit" || !bytes.Equal(<-s.data, data) {
			t.Fatalf("part %d: the file differs", part)
		}
	}

	out := t.TempDir()
	l, err := r.Download(Grant{}, download(data))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", DownloadCommand(l, "../../"+name))
	cmd.Dir = out
	if o, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, o)
	}
	// safeName keeps the name and drops the path.
	got, err := os.ReadFile(filepath.Join(out, name)) //nolint:gosec // a test directory
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("download: %v", err)
	}
	if all := names(t, dir, out); !slices.Equal(all, []string{name, name}) {
		t.Fatalf("files %q", all)
	}
}

func names(t *testing.T, dirs ...string) []string {
	t.Helper()
	var all []string
	for _, d := range dirs {
		es, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			all = append(all, e.Name())
		}
	}
	return all
}
