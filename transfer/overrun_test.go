package transfer_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/opwerm/mcp/transfer"
)

// Uploads in parts past the end of their link, on a fake clock.

const total = 1000

// sendPart sends the one byte at pos.
func sendPart(r *transfer.Registry, link string, pos int) *httptest.ResponseRecorder {
	return put(r, link, "a", "Content-Range",
		"bytes "+strconv.Itoa(pos)+"-"+strconv.Itoa(pos)+"/"+strconv.Itoa(total))
}

// deaths counts the Used events that say the time ran out.
func (e *events) deaths(t *testing.T) int {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, ev := range e.list {
		if ev.Type != transfer.Ended && ev.Reason == transfer.ReasonExpired {
			if ev.Type != transfer.Used || ev.Whole {
				t.Errorf("%+v", ev)
			}
			n++
		}
	}
	return n
}

func full(r *transfer.Registry) bool {
	_, err := r.Download(transfer.Grant{}, file(nil))
	return errors.Is(err, transfer.ErrTooMany)
}

func TestPartsGoOnPastTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ev events
		r := registry(t, transfer.Config{Audit: ev.add})
		defer r.Close()
		s := &store{}
		link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
		const n = 30 // every 50 s: 25 minutes for a link of 10
		for i := range n {
			status := http.StatusAccepted
			if i == n-1 {
				status = http.StatusCreated
			}
			w := put(r, link, "a", "Content-Range", "bytes "+strconv.Itoa(i)+"-"+strconv.Itoa(i)+"/30")
			want(t, w, status)
			time.Sleep(50 * time.Second)
		}
		if len(s.data) != n || s.counts() != [3]int{1, 1, 0} || ev.deaths(t) != 0 {
			t.Errorf("%d bytes, counts %v", len(s.data), s.counts())
		}
	})
}

// A part that runs when the end comes, and one that breaks past it.
func TestPartRunningAtTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := registry(t, transfer.Config{MaxLinks: 1})
		defer r.Close()
		s := &store{}
		link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
		want(t, put(r, link, "ab", "Content-Range", "bytes 0-1/8"), http.StatusAccepted)
		time.Sleep(30 * time.Second)

		body, send := io.Pipe()
		var w *httptest.ResponseRecorder
		done := make(chan struct{})
		go func() {
			defer close(done)
			w = do(r, http.MethodPut, link, body, "Content-Range", "bytes 2-3/8")
		}()
		synctest.Wait()
		time.Sleep(transfer.TTL)
		synctest.Wait()
		if !full(r) {
			t.Error("the upload lost its place")
		}
		want(t, put(r, link, "cd", "Content-Range", "bytes 2-3/8"), http.StatusNotFound)
		_, _ = io.WriteString(send, "cd")
		_ = send.Close()
		<-done
		want(t, w, http.StatusAccepted)

		time.Sleep(59 * time.Second)
		req := httptest.NewRequest(http.MethodPut, link, cut("e"))
		req.ContentLength = 2
		req.Header.Set("Content-Range", "bytes 4-5/8")
		broken := httptest.NewRecorder()
		r.ServeHTTP(broken, req)
		want(t, broken, http.StatusBadRequest)
		time.Sleep(59 * time.Second)
		want(t, put(r, link, "fgh", "Content-Range", "bytes 5-7/8"), http.StatusCreated)
		if string(s.data) != "abcdefgh" || full(r) {
			t.Errorf("data %q", s.data)
		}
	})
}

func TestGraceRunsOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ev events
		r := registry(t, transfer.Config{MaxLinks: 1, Audit: ev.add})
		defer r.Close()
		s := &store{}
		link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
		time.Sleep(transfer.TTL - 10*time.Second)
		want(t, sendPart(r, link, 0), http.StatusAccepted)

		time.Sleep(time.Minute - time.Nanosecond)
		synctest.Wait()
		if !full(r) || s.counts() != [3]int{1, 0, 0} {
			t.Fatalf("within the grace: counts %v", s.counts())
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait() // no request comes
		if s.counts() != [3]int{1, 0, 1} || ev.deaths(t) != 1 {
			t.Errorf("after the grace: counts %v, %d events", s.counts(), ev.deaths(t))
		}
		if full(r) {
			t.Error("the place is not free")
		}
		want(t, sendPart(r, link, 1), http.StatusNotFound)
	})
}

func TestPastTheEndOnlyTheNextPart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := registry(t, transfer.Config{})
		defer r.Close()
		s := &store{}
		link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
		unused := upload(t, r, transfer.Grant{}, transfer.Upload{}, &store{})
		plain := upload(t, r, transfer.Grant{}, transfer.Upload{}, &store{})
		time.Sleep(transfer.TTL - 30*time.Second)
		want(t, sendPart(r, link, 0), http.StatusAccepted)

		// A first part and a whole file that are still on the way at the end.
		var running []*httptest.ResponseRecorder
		var pipes []*io.PipeWriter
		done := make(chan struct{})
		for _, c := range []struct{ link, rng string }{{unused, "bytes 0-0/9"}, {plain, ""}} {
			body, send := io.Pipe()
			pipes = append(pipes, send)
			w := httptest.NewRecorder()
			running = append(running, w)
			req := httptest.NewRequest(http.MethodPut, c.link, body)
			if c.rng != "" {
				req.Header.Set("Content-Range", c.rng)
			}
			go func() {
				r.ServeHTTP(w, req)
				done <- struct{}{}
			}()
		}
		synctest.Wait()
		time.Sleep(40 * time.Second) // past the end, within the grace

		ref := get(r, base+"/unknown")
		for name, w := range map[string]*httptest.ResponseRecorder{
			"from 0":           sendPart(r, link, 0),
			"a gap":            sendPart(r, link, 2),
			"another size":     put(r, link, "a", "Content-Range", "bytes 1-1/999"),
			"a whole file":     put(r, link, "a"),
			"a bad range":      put(r, link, "a", "Content-Range", "bytes */1000"),
			"the wrong method": get(r, link),
		} {
			if w.Code != ref.Code || w.Body.String() != ref.Body.String() || !reflect.DeepEqual(w.Header(), ref.Header()) {
				t.Errorf("%s: %d %q differs from any ended link", name, w.Code, w.Body)
			}
		}
		for _, p := range pipes {
			_, _ = io.WriteString(p, "a")
			_ = p.Close()
			<-done
		}
		// Both may finish; only an upload that began in time goes on.
		if running[0].Code != http.StatusAccepted || running[1].Code != http.StatusCreated {
			t.Errorf("running: %d %d", running[0].Code, running[1].Code)
		}
		want(t, put(r, unused, "a", "Content-Range", "bytes 1-1/9"), http.StatusNotFound)
		want(t, sendPart(r, link, 1), http.StatusAccepted)
	})
}

func TestLastEndOfParts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ev events
		r := registry(t, transfer.Config{MaxLinks: 1, Audit: ev.add})
		defer r.Close()
		s := &store{}
		l, err := r.Upload(transfer.Grant{}, transfer.Upload{Limit: 1 << 20, Create: s.create})
		if err != nil {
			t.Fatal(err)
		}
		last := l.End.Add(time.Hour)
		n := 0
		for time.Now().Before(last) {
			want(t, sendPart(r, l.URL(), n), http.StatusAccepted)
			n++
			time.Sleep(50 * time.Second)
		}
		synctest.Wait()
		want(t, sendPart(r, l.URL(), n), http.StatusNotFound)
		if s.counts() != [3]int{1, 0, 1} || ev.deaths(t) != 1 || full(r) {
			t.Errorf("after %d parts: counts %v, %d events", n, s.counts(), ev.deaths(t))
		}
	})
}

func TestCloseDuringTheGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := registry(t, transfer.Config{})
		s := &store{}
		link := upload(t, r, transfer.Grant{}, transfer.Upload{}, s)
		time.Sleep(transfer.TTL - time.Second)
		want(t, sendPart(r, link, 0), http.StatusAccepted)
		time.Sleep(30 * time.Second)
		r.Close()
		if s.counts() != [3]int{1, 0, 1} {
			t.Errorf("counts %v", s.counts())
		}
		want(t, sendPart(r, link, 1), http.StatusNotFound)
		// The stopped timer does nothing later.
		time.Sleep(12 * time.Hour)
		synctest.Wait()
		if s.counts() != [3]int{1, 0, 1} {
			t.Errorf("counts %v", s.counts())
		}
	})
}
