package transfer_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/opwerm/mcp/tool"
	"github.com/opwerm/mcp/transfer"
)

const base = "https://notes.example/files"

// events collects what Audit is told.
type events struct {
	mu   sync.Mutex
	list []transfer.Event
}

func (e *events) add(ev transfer.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, ev)
}

func (e *events) last() transfer.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.list[len(e.list)-1]
}

func registry(t *testing.T, cfg transfer.Config) *transfer.Registry {
	t.Helper()
	if cfg.BaseURL == "" {
		cfg.BaseURL = base
	}
	r, err := transfer.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// store records what became of the tries of an upload.
type store struct {
	mu                        sync.Mutex
	created, committed, abort int
	data                      []byte // of the committed try
	createErr, writeErr       error
	commitErr                 error
}

type sink struct {
	s   *store
	buf bytes.Buffer
}

func (s *store) create(context.Context) (transfer.Sink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.createErr != nil {
		return nil, s.createErr
	}
	s.created++
	return &sink{s: s}, nil
}

func (k *sink) Write(p []byte) (int, error) {
	k.s.mu.Lock()
	defer k.s.mu.Unlock()
	if k.s.writeErr != nil {
		return 0, k.s.writeErr
	}
	return k.buf.Write(p)
}

func (k *sink) Commit(context.Context) (string, error) {
	k.s.mu.Lock()
	defer k.s.mu.Unlock()
	if k.s.commitErr != nil {
		return "", k.s.commitErr
	}
	k.s.committed++
	k.s.data = k.buf.Bytes()
	return "stored as 7", nil
}

func (k *sink) Abort() {
	k.s.mu.Lock()
	defer k.s.mu.Unlock()
	k.s.abort++
}

func (s *store) counts() [3]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return [3]int{s.created, s.committed, s.abort}
}

func file(data []byte) transfer.Download {
	sum := sha256.Sum256(data)
	return transfer.Download{
		Name: "report.pdf", Type: "application/pdf", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
		Open: func(_ context.Context, off int64) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(data[off:])), nil
		},
	}
}

func download(t *testing.T, r *transfer.Registry, g transfer.Grant, d transfer.Download) string {
	t.Helper()
	l, err := r.Download(g, d)
	if err != nil {
		t.Fatal(err)
	}
	return l.URL()
}

func upload(t *testing.T, r *transfer.Registry, g transfer.Grant, u transfer.Upload, s *store) string {
	t.Helper()
	if u.Limit == 0 {
		u.Limit = 1 << 20
	}
	if u.Create == nil {
		u.Create = s.create
	}
	l, err := r.Upload(g, u)
	if err != nil {
		t.Fatal(err)
	}
	return l.URL()
}

func do(r *transfer.Registry, method, link string, body io.Reader, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, link, body)
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func put(r *transfer.Registry, link, data string, header ...string) *httptest.ResponseRecorder {
	return do(r, http.MethodPut, link, strings.NewReader(data), header...)
}

func get(r *transfer.Registry, link string, header ...string) *httptest.ResponseRecorder {
	return do(r, http.MethodGet, link, nil, header...)
}

func want(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d %q, want %d", w.Code, w.Body, status)
	}
}

func TestDownloadOnce(t *testing.T) {
	var ev events
	r := registry(t, transfer.Config{Audit: ev.add})
	data := []byte("some invented report")
	link := download(t, r, transfer.Grant{Caller: []string{"issuer", "ann"}}, file(data))
	if !strings.HasPrefix(link, base+"/") || len(link) != len(base)+1+43 {
		t.Fatalf("link has not 256 bits: %d characters", len(link))
	}

	head := do(r, http.MethodHead, link, nil)
	want(t, head, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(len(data)) {
		t.Errorf("HEAD: %d bytes of body, length %q", head.Body.Len(), head.Header().Get("Content-Length"))
	}

	w := get(r, link)
	want(t, w, http.StatusOK)
	if !bytes.Equal(w.Body.Bytes(), data) {
		t.Errorf("body %q", w.Body)
	}
	sum := sha256.Sum256(data)
	for k, v := range map[string]string{
		"Content-Type":           "application/pdf",
		"Content-Disposition":    `attachment; filename="report.pdf"; filename*=UTF-8''report.pdf`,
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "no-store",
		"Referrer-Policy":        "no-referrer",
		"Accept-Ranges":          "bytes",
		"Repr-Digest":            "sha-256=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":",
	} {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	got := ev.last()
	if got.Type != transfer.Used || !got.Whole || got.Bytes != int64(len(data)) ||
		got.Reason != transfer.ReasonComplete || got.Number != ev.list[0].Number {
		t.Errorf("used event %+v", got)
	}
	made := ev.list[0]
	if made.Type != transfer.Made || made.Direction != transfer.Down || made.Label != "report.pdf" ||
		made.Size != int64(len(data)) || made.End.IsZero() || !reflect.DeepEqual(made.Caller, []string{"issuer", "ann"}) {
		t.Errorf("made event %+v", made)
	}

	want(t, get(r, link), http.StatusNotFound)
	want(t, do(r, http.MethodHead, link, nil), http.StatusNotFound)
}

func TestEmptyFile(t *testing.T) {
	r := registry(t, transfer.Config{})
	link := download(t, r, transfer.Grant{}, file(nil))
	want(t, get(r, link), http.StatusOK)
	want(t, get(r, link), http.StatusNotFound)
}

func TestUploadOnce(t *testing.T) {
	var ev events
	r := registry(t, transfer.Config{Audit: ev.add})
	s := &store{}
	link := upload(t, r, transfer.Grant{}, transfer.Upload{Purpose: "attachment", Name: "a.txt"}, s)

	w := put(r, link, "hello")
	want(t, w, http.StatusCreated)
	if w.Body.String() != "stored as 7" || string(s.data) != "hello" || s.counts() != [3]int{1, 1, 0} {
		t.Errorf("reply %q, data %q, counts %v", w.Body, s.data, s.counts())
	}
	if got := ev.last(); !got.Whole || got.Bytes != 5 || got.Direction != transfer.Up || got.Purpose != "attachment" {
		t.Errorf("used event %+v", got)
	}
	want(t, put(r, link, "again"), http.StatusNotFound)
	if s.counts() != [3]int{1, 1, 0} {
		t.Errorf("counts %v", s.counts())
	}
}

// Nothing tells one dead link from another.
func TestSameNotFound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := registry(t, transfer.Config{})
		defer r.Close()
		s := &store{}
		used := download(t, r, transfer.Grant{}, file([]byte("x")))
		want(t, get(r, used), http.StatusOK)
		ended := download(t, r, transfer.Grant{TTL: time.Second}, file([]byte("x")))
		time.Sleep(2 * time.Second)
		down := download(t, r, transfer.Grant{}, file([]byte("x")))
		up := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)

		unknown := base + "/" + strings.Repeat("A", 43)
		ref := get(r, unknown)
		want(t, ref, http.StatusNotFound)
		for name, w := range map[string]*httptest.ResponseRecorder{
			"used":               get(r, used),
			"ended":              get(r, ended),
			"GET of an upload":   get(r, up),
			"HEAD of an upload":  do(r, http.MethodHead, up, nil),
			"PUT of a download":  put(r, down, "x"),
			"PUT unknown":        put(r, unknown, "x"),
			"no token":           get(r, base+"/"),
			"outside the prefix": get(r, "https://notes.example/other/x"),
			"a longer path":      get(r, down+"/x"),
		} {
			// A recorder, unlike a server, keeps the body of a HEAD.
			if w.Code != ref.Code || w.Body.String() != ref.Body.String() || !reflect.DeepEqual(w.Header(), ref.Header()) {
				t.Errorf("%s: %d %q %v differs from %d %q %v",
					name, w.Code, w.Body, w.Header(), ref.Code, ref.Body, ref.Header())
			}
		}
		if s.counts() != [3]int{} {
			t.Errorf("counts %v", s.counts())
		}
		for _, m := range []string{http.MethodPost, http.MethodDelete} {
			a, b := do(r, m, down, nil), do(r, m, unknown, nil)
			want(t, a, http.StatusMethodNotAllowed)
			if a.Body.String() != b.Body.String() || !reflect.DeepEqual(a.Header(), b.Header()) {
				t.Errorf("%s tells a live link from an unknown one", m)
			}
		}
	})
}

// broken is a ResponseWriter whose client goes away after left bytes.
type broken struct {
	*httptest.ResponseRecorder
	left int
}

func (b *broken) Write(p []byte) (int, error) {
	if len(p) > b.left {
		n, _ := b.ResponseRecorder.Write(p[:b.left])
		b.left = 0
		return n, errors.New("gone")
	}
	b.left -= len(p)
	return b.ResponseRecorder.Write(p)
}

func TestDownloadGoesOn(t *testing.T) {
	var ev events
	r := registry(t, transfer.Config{Audit: ev.add})
	data := bytes.Repeat([]byte("0123456789abcdef"), 20000) // 320000 bytes, several chunks
	link := download(t, r, transfer.Grant{}, file(data))

	w := &broken{httptest.NewRecorder(), 150000}
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, link, nil))
	if got := ev.last(); got.Whole || got.Reason != transfer.ReasonBroken || got.Bytes != 2*65536 {
		t.Fatalf("after the break: %+v", got)
	}

	// Skipping ahead would let the end alone count as the whole file.
	skip := get(r, link, "Range", fmt.Sprintf("bytes=%d-", len(data)-1))
	want(t, skip, http.StatusRequestedRangeNotSatisfiable)
	if got := skip.Header().Get("Content-Range"); got != "bytes */320000" {
		t.Errorf("Content-Range %q", got)
	}
	want(t, get(r, link, "Range", "bytes=320000-"), http.StatusRequestedRangeNotSatisfiable)

	rest := get(r, link, "Range", "bytes=100000-")
	want(t, rest, http.StatusPartialContent)
	if got := rest.Header().Get("Content-Range"); got != "bytes 100000-319999/320000" {
		t.Errorf("Content-Range %q", got)
	}
	if !bytes.Equal(rest.Body.Bytes(), data[100000:]) {
		t.Error("the rest is wrong")
	}
	want(t, get(r, link), http.StatusNotFound)
}

func TestOtherRangesAreIgnored(t *testing.T) {
	r := registry(t, transfer.Config{})
	for _, h := range []string{"bytes=0-3", "bytes=-3", "bytes=0-1,3-", "items=1-", "bytes=x-", "bytes=+1-"} {
		w := get(r, download(t, r, transfer.Grant{}, file([]byte("abcdef"))), "Range", h)
		if w.Code != http.StatusOK || w.Body.String() != "abcdef" {
			t.Errorf("%q: %d %q", h, w.Code, w.Body)
		}
	}
}

func TestSourceFails(t *testing.T) {
	var ev events
	r := registry(t, transfer.Config{Audit: ev.add})
	d := file([]byte("abcdef"))
	open := d.Open
	fail, short := true, true
	d.Open = func(ctx context.Context, off int64) (io.ReadCloser, error) {
		if fail {
			fail = false
			return nil, errors.New("disk at /invented/path")
		}
		if short {
			short = false
			return io.NopCloser(strings.NewReader("abc")), nil
		}
		return open(ctx, off)
	}
	link := download(t, r, transfer.Grant{}, d)

	w := get(r, link)
	want(t, w, http.StatusBadGateway)
	if strings.Contains(w.Body.String(), "invented") || ev.last().Reason != transfer.ReasonSource {
		t.Errorf("%q %+v", w.Body, ev.last())
	}
	get(r, link)
	if got := ev.last(); got.Whole || got.Reason != transfer.ReasonSource {
		t.Errorf("a short source: %+v", got)
	}
	want(t, get(r, link), http.StatusOK)
	want(t, get(r, link), http.StatusNotFound)
}

func TestTwoAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ev events
		r := registry(t, transfer.Config{Audit: ev.add})
		defer r.Close()
		gate := make(chan struct{})
		d := file([]byte("abc"))
		open := d.Open
		d.Open = func(ctx context.Context, off int64) (io.ReadCloser, error) {
			<-gate
			return open(ctx, off)
		}
		down := download(t, r, transfer.Grant{}, d)
		s := &store{}
		up := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
		body, send := io.Pipe()

		var first, second *httptest.ResponseRecorder
		var wg sync.WaitGroup
		wg.Go(func() { first = get(r, down) })
		wg.Go(func() { second = do(r, http.MethodPut, up, body) })
		synctest.Wait()

		want(t, get(r, down), http.StatusConflict)
		if ev.last().Reason != transfer.ReasonBusy {
			t.Errorf("%+v", ev.last())
		}
		want(t, do(r, http.MethodHead, down, nil), http.StatusOK)
		want(t, put(r, up, "other"), http.StatusConflict)

		close(gate)
		_, _ = io.WriteString(send, "mine")
		_ = send.Close()
		wg.Wait()
		want(t, first, http.StatusOK)
		want(t, second, http.StatusCreated)
		if string(s.data) != "mine" || s.counts() != [3]int{1, 1, 0} {
			t.Errorf("data %q counts %v", s.data, s.counts())
		}
	})
}

func TestEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := registry(t, transfer.Config{})
		defer r.Close()
		now := time.Now()
		for name, c := range map[string]struct {
			grant transfer.Grant
			lasts time.Duration
		}{
			"default":          {transfer.Grant{}, 10 * time.Minute},
			"its own TTL":      {transfer.Grant{TTL: time.Hour}, time.Hour},
			"the token first":  {transfer.Grant{Until: now.Add(time.Minute)}, time.Minute},
			"the token later":  {transfer.Grant{Until: now.Add(time.Hour)}, 10 * time.Minute},
			"the token, short": {transfer.Grant{TTL: time.Hour, Until: now.Add(time.Minute)}, time.Minute},
		} {
			l, err := r.Download(c.grant, file([]byte("x")))
			if err != nil {
				t.Fatal(err)
			}
			if got := l.End.Sub(now); got != c.lasts {
				t.Errorf("%s: lasts %s, want %s", name, got, c.lasts)
			}
		}
		for _, g := range []transfer.Grant{{Until: now}, {Until: now.Add(-time.Second)}} {
			if _, err := r.Download(g, file(nil)); !errors.Is(err, transfer.ErrEnded) {
				t.Errorf("an ended caller got %v", err)
			}
		}

		link := download(t, r, transfer.Grant{}, file([]byte("x")))
		time.Sleep(10*time.Minute - time.Nanosecond)
		want(t, do(r, http.MethodHead, link, nil), http.StatusOK)
		time.Sleep(time.Nanosecond)
		want(t, get(r, link), http.StatusNotFound)
	})
}

func TestLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := registry(t, transfer.Config{MaxLinks: 3, MaxPerCaller: 2})
		defer r.Close()
		add := func(who string) error {
			_, err := r.Download(transfer.Grant{Caller: []string{"issuer", who}}, file(nil))
			return err
		}
		for _, c := range []struct {
			who  string
			want error
		}{{"ann", nil}, {"ann", nil}, {"ann", transfer.ErrCallerTooMany}, {"bob", nil}, {"eve", transfer.ErrTooMany}} {
			if err := add(c.who); !errors.Is(err, c.want) {
				t.Errorf("%s: %v, want %v", c.who, err, c.want)
			}
		}
		// No request comes: the end alone frees the places.
		time.Sleep(transfer.TTL)
		synctest.Wait()
		for range 2 {
			if err := add("ann"); err != nil {
				t.Errorf("after the end: %v", err)
			}
		}
	})
}

func TestUseFreesAPlace(t *testing.T) {
	r := registry(t, transfer.Config{MaxLinks: 1})
	want(t, get(r, download(t, r, transfer.Grant{}, file(nil))), http.StatusOK)
	download(t, r, transfer.Grant{}, file(nil))
}

func TestParts(t *testing.T) {
	var ev events
	r := registry(t, transfer.Config{Audit: ev.add})
	s := &store{}
	sum := sha256.Sum256([]byte("abcdefghij"))
	link := upload(t, r, transfer.Grant{}, transfer.Upload{SHA256: hex.EncodeToString(sum[:])}, s)
	part := func(rng, data string, status int, next string) {
		t.Helper()
		w := put(r, link, data, "Content-Range", rng)
		want(t, w, status)
		if got := w.Header().Get("Upload-Offset"); got != next {
			t.Errorf("%s: next %q, want %q", rng, got, next)
		}
	}
	part("bytes 0-3/10", "abcd", http.StatusAccepted, "4")
	if got := ev.last(); got.Whole || got.Reason != transfer.ReasonPart || got.Bytes != 4 {
		t.Errorf("%+v", got)
	}
	part("bytes 6-9/10", "ghij", http.StatusConflict, "4") // a gap
	part("bytes 2-5/10", "cdef", http.StatusConflict, "4") // an overlap
	part("bytes 4-7/12", "efgh", http.StatusConflict, "")  // another size
	part("bytes 4-7/10", "ef", http.StatusBadRequest, "")  // shorter than announced
	part("bytes 4-3/10", "", http.StatusBadRequest, "")
	part("bytes 4-10/10", "efghijk", http.StatusBadRequest, "")
	part("bytes */10", "", http.StatusBadRequest, "")
	if s.counts() != [3]int{1, 0, 0} {
		t.Fatalf("counts %v", s.counts())
	}
	part("bytes 4-7/10", "efgh", http.StatusAccepted, "8")
	part("bytes 8-9/10", "ij", http.StatusCreated, "")
	if string(s.data) != "abcdefghij" || s.counts() != [3]int{1, 1, 0} {
		t.Errorf("data %q counts %v", s.data, s.counts())
	}
	part("bytes 0-3/10", "abcd", http.StatusNotFound, "")
}

func TestPartsStartOver(t *testing.T) {
	r := registry(t, transfer.Config{})
	s := &store{}
	link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
	want(t, put(r, link, "old", "Content-Range", "bytes 0-2/6"), http.StatusAccepted)
	want(t, put(r, link, "new", "Content-Range", "bytes 0-2/6"), http.StatusAccepted)
	want(t, put(r, link, "end", "Content-Range", "bytes 3-5/6"), http.StatusCreated)
	if string(s.data) != "newend" || s.counts() != [3]int{2, 1, 1} {
		t.Errorf("data %q counts %v", s.data, s.counts())
	}
}

// cut is a body whose connection breaks after what it holds.
func cut(s string) io.Reader {
	return io.MultiReader(strings.NewReader(s), errReader{io.ErrUnexpectedEOF})
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestPartBreaks(t *testing.T) {
	var ev events
	r := registry(t, transfer.Config{Audit: ev.add})
	s := &store{}
	link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
	req := httptest.NewRequest(http.MethodPut, link, cut("abc"))
	req.ContentLength = 6
	req.Header.Set("Content-Range", "bytes 0-5/8")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	want(t, w, http.StatusBadRequest)
	if w.Header().Get("Upload-Offset") != "3" || ev.last().Reason != transfer.ReasonBroken {
		t.Fatalf("next %q, %+v", w.Header().Get("Upload-Offset"), ev.last())
	}
	want(t, put(r, link, "defgh", "Content-Range", "bytes 3-7/8"), http.StatusCreated)
	if string(s.data) != "abcdefgh" || s.counts() != [3]int{1, 1, 0} {
		t.Errorf("data %q counts %v", s.data, s.counts())
	}
}

// A body with no announced length must still not be longer than its part.
func TestPartTooLong(t *testing.T) {
	for _, n := range []int{3, 64 << 10, 128 << 10} {
		r := registry(t, transfer.Config{})
		s := &store{}
		link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
		w := do(r, http.MethodPut, link, io.MultiReader(strings.NewReader(strings.Repeat("a", n+1))),
			"Content-Range", fmt.Sprintf("bytes 0-%d/%d", n-1, n+10))
		want(t, w, http.StatusRequestEntityTooLarge)
		if s.counts() != [3]int{1, 0, 1} {
			t.Errorf("%d: counts %v", n, s.counts())
		}
	}
}

func TestFailedUploadMayBeTriedAgain(t *testing.T) {
	sum := sha256.Sum256([]byte("right"))
	for name, c := range map[string]struct {
		upload transfer.Upload
		send   func(*transfer.Registry, *store, string) *httptest.ResponseRecorder
		status int
		reason string
	}{
		"wrong hash": {
			upload: transfer.Upload{SHA256: strings.ToUpper(hex.EncodeToString(sum[:]))},
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				return put(r, l, "wrong")
			},
			status: 422, reason: transfer.ReasonHash,
		},
		"wrong hash in parts": {
			upload: transfer.Upload{SHA256: hex.EncodeToString(sum[:])},
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				put(r, l, "wro", "Content-Range", "bytes 0-2/5")
				return put(r, l, "ng", "Content-Range", "bytes 3-4/5")
			},
			status: 422, reason: transfer.ReasonHash,
		},
		"wrong size": {
			upload: transfer.Upload{Size: 5},
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				return put(r, l, "four")
			},
			status: 422, reason: transfer.ReasonSize,
		},
		"wrong size, not announced": {
			upload: transfer.Upload{Size: 5},
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				return do(r, http.MethodPut, l, io.MultiReader(strings.NewReader("four")))
			},
			status: 422, reason: transfer.ReasonSize,
		},
		"wrong size in parts": {
			upload: transfer.Upload{Size: 5},
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				return put(r, l, "fou", "Content-Range", "bytes 0-2/4")
			},
			status: 422, reason: transfer.ReasonSize,
		},
		"over the limit": {
			upload: transfer.Upload{Limit: 5},
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				return put(r, l, "123456")
			},
			status: 413, reason: transfer.ReasonTooLarge,
		},
		"over the limit, not announced": {
			upload: transfer.Upload{Limit: 5},
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				return do(r, http.MethodPut, l, io.MultiReader(strings.NewReader("123456")))
			},
			status: 413, reason: transfer.ReasonTooLarge,
		},
		"over the limit in parts": {
			upload: transfer.Upload{Limit: 5},
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				return put(r, l, "123", "Content-Range", "bytes 0-2/6")
			},
			status: 413, reason: transfer.ReasonTooLarge,
		},
		"broken": {
			send: func(r *transfer.Registry, _ *store, l string) *httptest.ResponseRecorder {
				return do(r, http.MethodPut, l, cut("ri"))
			},
			status: 400, reason: transfer.ReasonBroken,
		},
		"Create fails": {
			send: func(r *transfer.Registry, s *store, l string) *httptest.ResponseRecorder {
				s.createErr = errors.New("no room on /invented")
				defer func() { s.createErr = nil }()
				return put(r, l, "right")
			},
			status: 500, reason: transfer.ReasonSink,
		},
		"Write fails": {
			send: func(r *transfer.Registry, s *store, l string) *httptest.ResponseRecorder {
				s.writeErr = errors.New("no room on /invented")
				defer func() { s.writeErr = nil }()
				return put(r, l, "right")
			},
			status: 500, reason: transfer.ReasonSink,
		},
		"Commit fails": {
			send: func(r *transfer.Registry, s *store, l string) *httptest.ResponseRecorder {
				s.commitErr = errors.New("no room on /invented")
				defer func() { s.commitErr = nil }()
				return put(r, l, "right")
			},
			status: 500, reason: transfer.ReasonSink,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var ev events
			r := registry(t, transfer.Config{Audit: ev.add})
			s := &store{}
			link := upload(t, r, transfer.Grant{}, c.upload, s)
			w := c.send(r, s, link)
			want(t, w, c.status)
			if got := ev.last(); got.Whole || got.Reason != c.reason {
				t.Errorf("%+v", got)
			}
			if strings.Contains(w.Body.String(), "invented") {
				t.Errorf("the answer tells %q", w.Body)
			}
			if n := s.counts(); n[1] != 0 || n[2] != n[0] {
				t.Errorf("created, committed, aborted = %v", n)
			}
			want(t, put(r, link, "right"), http.StatusCreated)
			if string(s.data) != "right" {
				t.Errorf("data %q", s.data)
			}
		})
	}
}

func TestSinkMayExplain(t *testing.T) {
	r := registry(t, transfer.Config{})
	s := &store{commitErr: fmt.Errorf("check: %w", tool.LogText("this type of file is not accepted"))}
	w := put(r, upload(t, r, transfer.Grant{}, transfer.Upload{}, s), "x")
	want(t, w, http.StatusUnprocessableEntity)
	if w.Body.String() != "this type of file is not accepted\n" {
		t.Errorf("%q", w.Body)
	}
}

func TestEndedUploadIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := registry(t, transfer.Config{})
		defer r.Close()

		// Idle at the end: aborted without a request.
		s := &store{}
		link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
		want(t, put(r, link, "ab", "Content-Range", "bytes 0-1/4"), http.StatusAccepted)
		time.Sleep(transfer.TTL)
		synctest.Wait()
		if s.counts() != [3]int{1, 0, 1} {
			t.Errorf("idle: %v", s.counts())
		}

		// A request that began in time may finish; if it does not bring the
		// rest, the try is dropped.
		for _, whole := range []bool{true, false} {
			s := &store{}
			link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
			body, send := io.Pipe()
			var w *httptest.ResponseRecorder
			done := make(chan struct{})
			go func() {
				defer close(done)
				w = do(r, http.MethodPut, link, body)
			}()
			synctest.Wait()
			time.Sleep(transfer.TTL)
			want(t, put(r, link, "other"), http.StatusNotFound)
			_, _ = io.WriteString(send, "abcd")
			if whole {
				_ = send.Close()
			} else {
				_ = send.CloseWithError(io.ErrUnexpectedEOF)
			}
			<-done
			if whole && (w.Code != http.StatusCreated || s.counts() != [3]int{1, 1, 0}) {
				t.Errorf("whole: %d %v", w.Code, s.counts())
			}
			if !whole && s.counts() != [3]int{1, 0, 1} {
				t.Errorf("broken: %v", s.counts())
			}
		}
	})
}

func TestClose(t *testing.T) {
	var ev events
	r := registry(t, transfer.Config{Audit: ev.add})
	s := &store{}
	up := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
	down := download(t, r, transfer.Grant{}, file([]byte("x")))
	want(t, put(r, up, "ab", "Content-Range", "bytes 0-1/4"), http.StatusAccepted)
	r.Close()
	r.Close()
	want(t, put(r, up, "cd", "Content-Range", "bytes 2-3/4"), http.StatusNotFound)
	want(t, get(r, down), http.StatusNotFound)
	if s.counts() != [3]int{1, 0, 1} {
		t.Errorf("counts %v", s.counts())
	}
	if _, err := r.Download(transfer.Grant{}, file(nil)); !errors.Is(err, transfer.ErrClosed) {
		t.Errorf("after Close: %v", err)
	}
}

func TestNoLeak(t *testing.T) {
	var ev events
	r := registry(t, transfer.Config{Audit: ev.add})
	l, err := r.Download(transfer.Grant{}, file([]byte("x")))
	if err != nil {
		t.Fatal(err)
	}
	secret := l.URL()[len(base)+1:]

	type holder struct {
		Link   transfer.Link
		hidden transfer.Link // fmt calls no method of an unexported field
		all    []any
	}
	h := holder{Link: l, hidden: l, all: []any{l, &l}}
	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		fmt.Fprintf(&out, verb+verb+verb+verb+"\n", l, &l, h, r)
	}
	j, err := json.Marshal([]any{l, h, ev.list})
	if err != nil {
		t.Fatal(err)
	}
	out.Write(j)
	log := slog.New(slog.NewJSONHandler(&out, nil))
	log.Info("x", "link", l, "holder", h)
	slog.New(slog.NewTextHandler(&out, nil)).Info("x", "link", l, "holder", h)

	want(t, get(r, l.URL()), http.StatusOK)
	want(t, get(r, l.URL()), http.StatusNotFound)
	fmt.Fprintf(&out, "%+v", ev.list)

	text := out.String()
	for _, s := range []string{secret, hex.EncodeToString([]byte(secret))} {
		if strings.Contains(text, s) {
			t.Error("the secret is in the output")
		}
	}
	if !strings.Contains(text, l.Number) || strings.Contains(secret, l.Number) {
		t.Error("the link number does not name the link on its own")
	}
}

func TestRefusedOffers(t *testing.T) {
	r := registry(t, transfer.Config{})
	s := &store{}
	for name, u := range map[string]transfer.Upload{
		"no limit":        {Create: s.create},
		"no Create":       {Limit: 1},
		"size over limit": {Create: s.create, Limit: 1, Size: 2},
		"negative size":   {Create: s.create, Limit: 1, Size: -1},
		"bad hash":        {Create: s.create, Limit: 1, SHA256: "abc"},
	} {
		if _, err := r.Upload(transfer.Grant{}, u); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	bad := file(nil)
	bad.Size = -1
	for name, d := range map[string]transfer.Download{"no Open": {}, "no size": bad} {
		if _, err := r.Download(transfer.Grant{}, d); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := r.Download(transfer.Grant{TTL: -1}, file(nil)); err == nil {
		t.Error("a negative TTL accepted")
	}
	for _, u := range []string{"", "notes.example/files", "ftp://notes.example", "https:///x",
		"https://u@notes.example", "https://notes.example/?a=1", "https://notes.example/#a"} {
		if _, err := transfer.New(transfer.Config{BaseURL: u}); err == nil {
			t.Errorf("BaseURL %q accepted", u)
		}
	}
	for _, c := range []transfer.Config{{BaseURL: base, MaxLinks: -1}, {BaseURL: base, MaxPerCaller: -1}} {
		if _, err := transfer.New(c); err == nil {
			t.Error("a negative limit accepted")
		}
	}
}

// A Registry under a bare host, on a mux of the server's.
func TestMounted(t *testing.T) {
	for _, b := range []string{"http://notes.example", "http://notes.example/", "http://notes.example/a/b/"} {
		r := registry(t, transfer.Config{BaseURL: b})
		link := download(t, r, transfer.Grant{}, file([]byte("x")))
		u, err := url.Parse(link)
		if err != nil || strings.Contains(u.Path, "//") {
			t.Fatalf("link under %q has a bad path", b)
		}
		mux := http.NewServeMux()
		mux.Handle(u.Path[:strings.LastIndex(u.Path, "/")+1], r)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, link, nil))
		want(t, w, http.StatusOK)
	}
}
