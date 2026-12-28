package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/opwerm/mcp/tool"
)

// chunk is what must move within one stall time: a transfer of any length goes
// on while it moves, and one that trickles or stops is cut.
const chunk = 64 << 10

// offsetHeader tells the sender of parts where the next one starts.
const offsetHeader = "Upload-Offset"

// request is one GET or PUT that holds a link.
type request struct {
	reg *Registry
	w   http.ResponseWriter
	r   *http.Request
	rc  *http.ResponseController
	l   *link

	bytes int64 // moved by this request
	// handed is what a download gave to the connection, with the chunk that
	// failed: the caller may have some of that one too.
	handed int64
}

// ServeHTTP serves the links: GET and HEAD of a download, PUT of an upload.
// Every link that is unknown, used, ended or of the other direction gets the
// same answer.
func (reg *Registry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut:
	default:
		h.Set("Allow", "GET, HEAD, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token, ok := strings.CutPrefix(r.URL.Path, reg.prefix)
	if !ok {
		notFound(w)
		return
	}
	id := sha256.Sum256([]byte(token))
	rc := http.NewResponseController(w)

	reg.mu.Lock()
	// A lookup by the hash: how long it takes says nothing that helps to
	// guess a secret.
	l := reg.links[id]
	if l == nil || (l.up != nil) != (r.Method == http.MethodPut) || !reg.open(l, r) {
		reg.mu.Unlock()
		notFound(w)
		return
	}
	if r.Method == http.MethodHead {
		reg.mu.Unlock()
		describe(h, l.down)
		h.Set("Content-Length", strconv.FormatInt(l.down.Size, 10))
		return
	}
	if l.busy {
		reg.mu.Unlock()
		reg.tell(l, Event{Type: Used, Reason: ReasonBusy})
		http.Error(w, "another request is using this link", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), reg.last(l))
	defer cancel()
	l.busy = true
	l.cut = func() {
		cancel()
		past := time.Unix(1, 0)
		_ = rc.SetReadDeadline(past)
		_ = rc.SetWriteDeadline(past)
	}
	reg.running[l] = struct{}{}
	reg.work.Add(1)
	reg.mu.Unlock()

	q := &request{reg: reg, w: w, r: r.WithContext(ctx), rc: rc, l: l}
	defer reg.release(q)
	if l.down != nil {
		q.get()
	} else {
		q.put()
	}
}

func notFound(w http.ResponseWriter) {
	http.Error(w, "no such link", http.StatusNotFound)
}

// open reports whether l takes r. Past the end that is only the next part of
// an upload that may go on. The caller holds reg.mu.
func (reg *Registry) open(l *link, r *http.Request) bool {
	now := time.Now()
	if now.Before(l.end) {
		return true
	}
	if l.busy || !l.started || !now.Before(reg.until(l)) {
		return false
	}
	start, _, total, ok := contentRange(r.Header.Get("Content-Range"))
	return ok && start == l.pos && total == l.total
}

// release ends a request's hold of its link.
func (reg *Registry) release(q *request) {
	defer reg.work.Done()
	l := q.l
	reg.mu.Lock()
	delete(reg.running, l)
	l.busy, l.cut = false, nil
	if l.sink == nil {
		l.started = false
	}
	l.bytes += q.bytes
	if q.bytes > 0 {
		l.moved = time.Now()
	}
	if !time.Now().Before(l.end) && !l.gone {
		if time.Now().Before(reg.last(l)) {
			l.timer.Reset(time.Until(reg.until(l))) // at once, if passed
		} else {
			reg.remove(l) // the request's own event said why
		}
	}
	gone, why := l.gone, ReasonExpired
	if reg.closed {
		why = ReasonClosed
	}
	reg.mu.Unlock()
	if gone {
		reg.finish(l, why)
	}
}

// arm sets a new deadline through set, unless Close has cut the request or
// the link's last end has come. No deadline reaches past that end.
func (q *request) arm(set func(time.Time) error) bool {
	q.reg.mu.Lock()
	defer q.reg.mu.Unlock()
	now, last := time.Now(), q.reg.last(q.l)
	if q.reg.closed || !now.Before(last) {
		return false
	}
	t := now.Add(q.reg.stall)
	if t.After(last) {
		t = last
	}
	_ = set(t) // not every ResponseWriter can
	return true
}

func (q *request) closed() bool {
	q.reg.mu.Lock()
	defer q.reg.mu.Unlock()
	return q.reg.closed
}

// used records the request. whole also uses the link up.
func (q *request) used(reason string, whole bool) {
	if whole {
		q.reg.mu.Lock()
		q.l.whole = true
		q.reg.remove(q.l)
		q.reg.mu.Unlock()
	} else if q.closed() {
		reason = ReasonClosed
	} else if !time.Now().Before(q.reg.last(q.l)) {
		reason = ReasonExpired
	}
	q.reg.tell(q.l, Event{Type: Used, Bytes: q.bytes, Whole: whole, Reason: reason})
}

// fail records the request and answers it.
func (q *request) fail(status int, reason, msg string) {
	q.used(reason, false)
	http.Error(q.w, msg, status)
}

func describe(h http.Header, d *Download) {
	typ := d.Type
	if _, _, err := mime.ParseMediaType(typ); err != nil {
		typ = "application/octet-stream"
	}
	h.Set("Content-Type", typ)
	h.Set("Content-Disposition", disposition(d.Name))
	h.Set("Accept-Ranges", "bytes")
	if sum, err := hex.DecodeString(d.SHA256); err == nil && len(sum) > 0 {
		h.Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(sum)+":")
	}
}

// rangeFrom reads "bytes=N-", the only range served. Any other form is
// ignored, as HTTP allows: the answer is the whole file.
func rangeFrom(s string) (int64, bool) {
	s, ok := strings.CutPrefix(s, "bytes=")
	if !ok {
		return 0, false
	}
	s, ok = strings.CutSuffix(s, "-")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 63)
	return int64(n), err == nil
}

func (q *request) get() {
	l, d, h := q.l, q.l.down, q.w.Header()
	from, partial := rangeFrom(q.r.Header.Get("Range"))
	// A range may go back, not skip past what was handed out: else the end
	// alone would count as the whole file.
	if partial && (from > l.sent || from >= d.Size) {
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(d.Size, 10))
		q.fail(http.StatusRequestedRangeNotSatisfiable, ReasonOrder,
			"the range must start within what was already sent")
		return
	}
	src, err := d.Open(q.r.Context(), from)
	if err != nil {
		q.fail(http.StatusBadGateway, ReasonSource, "the file cannot be read")
		return
	}
	defer func() { _ = src.Close() }()

	describe(h, d)
	h.Set("Content-Length", strconv.FormatInt(d.Size-from, 10))
	status := http.StatusOK
	if partial {
		h.Set("Content-Range", "bytes "+strconv.FormatInt(from, 10)+"-"+
			strconv.FormatInt(d.Size-1, 10)+"/"+strconv.FormatInt(d.Size, 10))
		status = http.StatusPartialContent
	}
	if !q.arm(q.rc.SetWriteDeadline) {
		q.used(ReasonClosed, false)
		panic(http.ErrAbortHandler)
	}
	q.w.WriteHeader(status)

	reason := q.send(src, from)
	l.sent = max(l.sent, from+q.handed)
	if reason != ReasonComplete {
		// The answer is shorter than announced, so the connection is closed.
		q.used(reason, false)
		return
	}
	// The next request on this connection must not inherit the deadline.
	_ = q.rc.SetWriteDeadline(time.Time{})
	q.used(reason, true)
}

// send copies the file from offset from to the end.
func (q *request) send(src io.Reader, from int64) string {
	buf := make([]byte, chunk)
	for left := q.l.down.Size - from; left > 0; {
		n, err := io.ReadFull(src, buf[:min(left, chunk)])
		if n > 0 {
			if !q.arm(q.rc.SetWriteDeadline) {
				return ReasonClosed
			}
			q.handed += int64(n)
			if _, werr := q.w.Write(buf[:n]); werr != nil {
				return ReasonBroken
			}
			if ferr := q.flush(); ferr != nil {
				return ReasonBroken
			}
			q.bytes += int64(n)
			left -= int64(n)
		}
		if err != nil && left > 0 {
			return ReasonSource
		}
	}
	if q.flush() != nil {
		return ReasonBroken
	}
	return ReasonComplete
}

func (q *request) flush() error {
	err := q.rc.Flush()
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}

// part is what a PUT announces: a whole file, or one part of it.
type part struct {
	parts  bool
	start  int64
	length int64 // -1: until the body ends
	total  int64 // parts only
	max    int64 // the most the body may hold
}

// contentRange reads "bytes S-E/T".
func contentRange(s string) (start, end, total int64, ok bool) {
	s, ok = strings.CutPrefix(s, "bytes ")
	span, all, ok2 := strings.Cut(s, "/")
	first, last, ok3 := strings.Cut(span, "-")
	if !ok || !ok2 || !ok3 {
		return 0, 0, 0, false
	}
	var n [3]uint64
	for i, v := range []string{first, last, all} {
		var err error
		if n[i], err = strconv.ParseUint(v, 10, 63); err != nil {
			return 0, 0, 0, false
		}
	}
	start, end, total = int64(n[0]), int64(n[1]), int64(n[2])
	return start, end, total, start <= end && end < total
}

// announced checks the headers of a PUT against the link; on a refusal it has
// answered.
func (q *request) announced() (part, bool) {
	l, u, length := q.l, q.l.up, q.r.ContentLength
	header := q.r.Header.Get("Content-Range")
	if header == "" {
		switch {
		case length > u.Limit:
			q.fail(http.StatusRequestEntityTooLarge, ReasonTooLarge, tooLarge(u.Limit))
		case u.Size > 0 && length >= 0 && length != u.Size:
			q.fail(http.StatusUnprocessableEntity, ReasonSize, "the file does not have the expected size")
		default:
			return part{length: length, max: u.Limit}, true
		}
		return part{}, false
	}
	start, end, total, ok := contentRange(header)
	switch {
	case !ok || length >= 0 && length != end-start+1:
		q.fail(http.StatusBadRequest, ReasonRequest,
			"Content-Range must be \"bytes first-last/size\" and fit the body")
	case total > u.Limit:
		q.fail(http.StatusRequestEntityTooLarge, ReasonTooLarge, tooLarge(u.Limit))
	case u.Size > 0 && total != u.Size:
		q.fail(http.StatusUnprocessableEntity, ReasonSize, "the file does not have the expected size")
	case start != 0 && start != l.pos:
		// A part from 0 starts over; anything else must follow.
		q.w.Header().Set(offsetHeader, strconv.FormatInt(l.pos, 10))
		q.fail(http.StatusConflict, ReasonOrder,
			"a gap or an overlap: the next byte expected is "+strconv.FormatInt(l.pos, 10))
	case start != 0 && total != l.total:
		q.fail(http.StatusConflict, ReasonRequest, "the size differs from that of the earlier parts")
	default:
		return part{parts: true, start: start, length: end - start + 1, total: total, max: end - start + 1}, true
	}
	return part{}, false
}

func tooLarge(limit int64) string {
	return "larger than the limit of " + strconv.FormatInt(limit, 10) + " bytes"
}

func (q *request) put() {
	l, u := q.l, q.l.up
	p, ok := q.announced()
	if !ok {
		return
	}
	if p.start == 0 {
		l.abort()
		q.reg.mu.Lock()
		l.started = false // until this part is accepted
		q.reg.mu.Unlock()
	}
	if l.sink == nil {
		sink, err := u.Create(l.ctx)
		if err != nil {
			q.sinkFailed(err)
			return
		}
		l.sink, l.sum, l.total = sink, sha256.New(), p.total
	}

	switch reason, err := q.receive(p); reason {
	case ReasonComplete:
	case ReasonSink:
		l.abort()
		q.sinkFailed(err)
		return
	case ReasonTooLarge:
		l.abort()
		q.fail(http.StatusRequestEntityTooLarge, reason, "the body is longer than allowed")
		return
	default:
		// What a part brought stays; a whole file starts over.
		if !p.parts {
			l.abort()
		}
		q.w.Header().Set(offsetHeader, strconv.FormatInt(l.pos, 10))
		q.fail(http.StatusBadRequest, reason,
			"the body ended early: the next byte expected is "+strconv.FormatInt(l.pos, 10))
		return
	}

	if p.parts && l.pos < p.total {
		if p.start == 0 && time.Now().Before(l.end) {
			q.reg.mu.Lock()
			l.started = true
			q.reg.mu.Unlock()
		}
		q.w.Header().Set(offsetHeader, strconv.FormatInt(l.pos, 10))
		q.used(ReasonPart, false)
		q.w.WriteHeader(http.StatusAccepted)
		return
	}
	if u.Size > 0 && l.pos != u.Size {
		l.abort()
		q.fail(http.StatusUnprocessableEntity, ReasonSize, "the file does not have the expected size")
		return
	}
	if u.SHA256 != "" && hex.EncodeToString(l.sum.Sum(nil)) != u.SHA256 {
		l.abort()
		q.fail(http.StatusUnprocessableEntity, ReasonHash, "the file does not have the expected SHA-256")
		return
	}
	if q.closed() {
		q.fail(http.StatusServiceUnavailable, ReasonClosed, "the server is stopping")
		return
	}
	reply, err := l.sink.Commit(l.ctx)
	if err != nil {
		l.abort()
		q.sinkFailed(err)
		return
	}
	l.sink = nil
	q.used(ReasonComplete, true)
	q.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	q.w.WriteHeader(http.StatusCreated)
	_, _ = io.WriteString(q.w, reply)
}

func (q *request) sinkFailed(err error) {
	var text tool.LogText
	if errors.As(err, &text) {
		q.fail(http.StatusUnprocessableEntity, ReasonSink, string(text))
		return
	}
	q.fail(http.StatusInternalServerError, ReasonSink, "the file could not be stored")
}

// receive copies the body into the sink. The error is the sink's.
func (q *request) receive(p part) (string, error) {
	l := q.l
	buf := make([]byte, chunk+1)
	var got int64
	for p.length < 0 || got < p.length {
		if !q.arm(q.rc.SetReadDeadline) {
			return ReasonClosed, nil
		}
		// One byte more than allowed shows a body that is too long.
		size := int64(chunk)
		if left := p.max - got; left <= chunk {
			size = left + 1
		}
		n, err := fill(q.r.Body, buf[:size])
		if int64(n) > p.max-got {
			return ReasonTooLarge, nil
		}
		if n > 0 {
			m, werr := l.sink.Write(buf[:n])
			if werr == nil && m != n {
				werr = io.ErrShortWrite
			}
			if werr != nil {
				return ReasonSink, werr
			}
			_, _ = l.sum.Write(buf[:n])
			got += int64(n)
			q.bytes += int64(n)
			l.pos += int64(n)
		}
		switch {
		case err == nil:
		case err == io.EOF: //nolint:errorlint // only the bare EOF is a clean end
			if p.length >= 0 && got < p.length {
				return ReasonBroken, nil
			}
			return ReasonComplete, nil
		// Every announced byte is here: what broke after them does not matter.
		case got == p.length:
			return ReasonComplete, nil
		default:
			return ReasonBroken, nil
		}
	}
	return ReasonComplete, nil
}

// fill reads until buf is full or r fails. Unlike io.ReadFull it gives r's own
// error: a body cut short is ErrUnexpectedEOF, a clean end is EOF.
func fill(r io.Reader, buf []byte) (n int, err error) {
	for n < len(buf) && err == nil {
		var m int
		m, err = r.Read(buf[n:])
		n += m
	}
	return n, err
}
