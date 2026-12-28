package transfer_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/opwerm/mcp/transfer"
)

// closing lists the closing facts of each link: its Ended events and the Used
// ones with Whole.
func (e *events) closing() map[string][]transfer.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	m := map[string][]transfer.Event{}
	for _, ev := range e.list {
		switch {
		case ev.Type == transfer.Made:
			m[ev.Number] = append(m[ev.Number], []transfer.Event{}...)
		case ev.Type == transfer.Ended || ev.Whole:
			m[ev.Number] = append(m[ev.Number], ev)
		}
	}
	return m
}

// one wants exactly one link, with exactly one closing fact.
func (e *events) one(t *testing.T, typ, reason string, bytes int64) {
	t.Helper()
	m := e.closing()
	if len(m) != 1 {
		t.Fatalf("%d links", len(m))
	}
	for _, c := range m {
		if len(c) != 1 || c[0].Type != typ || c[0].Reason != reason || c[0].Bytes != bytes ||
			c[0].Whole != (typ == transfer.Used) {
			t.Errorf("closing: %+v", c)
		}
	}
}

func (e *events) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.list)
}

// later lets every timer of a link fire, then closes, twice.
func later(r *transfer.Registry) {
	time.Sleep(3 * time.Hour)
	synctest.Wait()
	r.Close()
	r.Close()
}

func TestEveryLinkEndsOnce(t *testing.T) {
	type c struct {
		upload bool
		use    func(*testing.T, *transfer.Registry, string)
		typ    string
		reason string // if the timer ends it
		bytes  int64
	}
	for name, c := range map[string]c{
		"download, never used": {
			use: func(*testing.T, *transfer.Registry, string) {},
			typ: transfer.Ended, reason: transfer.ReasonExpired,
		},
		"upload, never used": {
			upload: true,
			use:    func(*testing.T, *transfer.Registry, string) {},
			typ:    transfer.Ended, reason: transfer.ReasonExpired,
		},
		"download, broken twice": {
			use: func(_ *testing.T, r *transfer.Registry, l string) {
				for range 2 {
					w := &broken{httptest.NewRecorder(), 70000}
					r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, l, nil))
				}
			},
			typ: transfer.Ended, reason: transfer.ReasonExpired, bytes: 2 * 65536,
		},
		"upload, parts that stop": {
			upload: true,
			use: func(t *testing.T, r *transfer.Registry, l string) {
				want(t, put(r, l, "ab", "Content-Range", "bytes 0-1/8"), http.StatusAccepted)
				want(t, put(r, l, "c", "Content-Range", "bytes 2-2/8"), http.StatusAccepted)
			},
			typ: transfer.Ended, reason: transfer.ReasonExpired, bytes: 3,
		},
		"download, whole": {
			use: func(t *testing.T, r *transfer.Registry, l string) { want(t, get(r, l), http.StatusOK) },
			typ: transfer.Used, reason: transfer.ReasonComplete, bytes: 200000,
		},
		"upload, whole": {
			upload: true,
			use:    func(t *testing.T, r *transfer.Registry, l string) { want(t, put(r, l, "abc"), http.StatusCreated) },
			typ:    transfer.Used, reason: transfer.ReasonComplete, bytes: 3,
		},
	} {
		for _, closed := range []bool{false, true} {
			if closed {
				name += ", then Close"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var ev events
					r := registry(t, transfer.Config{Audit: ev.add})
					var link string
					if c.upload {
						link = upload(t, r, transfer.Grant{}, transfer.Upload{}, &store{})
					} else {
						link = download(t, r, transfer.Grant{}, file(make([]byte, 200000)))
					}
					c.use(t, r, link)
					reason := c.reason
					if closed {
						r.Close()
						if c.typ == transfer.Ended {
							reason = transfer.ReasonClosed
						}
						ev.one(t, c.typ, reason, c.bytes) // told before Close returns
					}
					later(r)
					ev.one(t, c.typ, reason, c.bytes)
				})
			})
		}
	}
}

// A request that runs past the end of its link: the closing fact waits for it.
func TestEndWaitsForTheRequest(t *testing.T) {
	for name, c := range map[string]struct {
		whole, closed bool
		typ, reason   string
		bytes         int64
	}{
		"finishes":     {whole: true, typ: transfer.Used, reason: transfer.ReasonComplete, bytes: 4},
		"breaks":       {typ: transfer.Ended, reason: transfer.ReasonExpired, bytes: 2},
		"cut by Close": {closed: true, typ: transfer.Ended, reason: transfer.ReasonClosed, bytes: 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var ev events
				r := registry(t, transfer.Config{Audit: ev.add})
				link := upload(t, r, transfer.Grant{}, transfer.Upload{}, &store{})
				body, send := io.Pipe()
				done := make(chan struct{})
				go func() {
					defer close(done)
					do(r, http.MethodPut, link, body)
				}()
				_, _ = io.WriteString(send, "ab")
				time.Sleep(transfer.TTL + time.Second)
				synctest.Wait()
				if ev.count() != 1 {
					t.Errorf("told %d events while the request runs", ev.count())
				}
				var closing chan struct{}
				if c.closed {
					// The recorder has no deadline to cut the read with.
					closing = make(chan struct{})
					go func() { r.Close(); close(closing) }()
					synctest.Wait()
				}
				if c.whole {
					_, _ = io.WriteString(send, "cd")
					_ = send.Close()
				} else {
					_ = send.CloseWithError(io.ErrUnexpectedEOF)
				}
				<-done
				if closing != nil {
					<-closing
				}
				later(r)
				ev.one(t, c.typ, c.reason, c.bytes)
			})
		})
	}
}

// An upload in parts that dies keeps its Used event of before, then ends.
func TestExpiredPartsKeepTheirUsedEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ev events
		r := registry(t, transfer.Config{Audit: ev.add})
		link := upload(t, r, transfer.Grant{}, transfer.Upload{}, &store{})
		time.Sleep(transfer.TTL - time.Second)
		want(t, sendPart(r, link, 0), http.StatusAccepted)
		later(r)
		var got []string
		for _, e := range ev.list {
			got = append(got, e.Type+" "+e.Reason)
		}
		if w := []string{"made ", "used part", "used expired", "ended expired"}; !slices.Equal(got, w) {
			t.Errorf("events %q", got)
		}
	})
}
