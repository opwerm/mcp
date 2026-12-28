// Package transfer gives a server one-time links, so that a file goes between
// the server and the caller's disk with one curl and its bytes never pass
// through a model.
//
// The link is the credential: a curl in a shell carries no token. So a link is
// for one file, one direction and one use, holds 256 random bits, and starts a
// transfer only for some minutes (see Grant.TTL for what may run longer). The
// registry keeps only the SHA-256 of the bits, in memory: nothing is signed,
// there is no key, and a restart ends every link.
//
// Registry is the handler of the links. Route their path to it past whatever
// checks tokens, and keep that path out of access logs: it is the link.
package transfer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/opwerm/mcp/tool"
)

// The defaults of Config and Grant.
const (
	// TTL is how long a link lasts if the Grant does not say.
	TTL          = 10 * time.Minute
	maxLinks     = 256
	maxPerCaller = 16
	// overrun is how long past a link's end anything may still run: an upload
	// in parts that keeps moving, or a request that began in time.
	overrun = time.Hour
)

// Refusals to make a link.
const (
	ErrTooMany       = tool.LogText("too many open links")
	ErrCallerTooMany = tool.LogText("too many open links of this caller")
	ErrEnded         = tool.LogText("the caller's access has ended")
	ErrClosed        = tool.LogText("the links are closed")
)

// Config of a Registry.
type Config struct {
	// BaseURL is the URL under which callers reach the Registry, for example
	// "https://notes.example/files". A link is BaseURL, "/" and the secret.
	BaseURL string
	// MaxLinks limits the open links in all; 0 means 256.
	MaxLinks int
	// MaxPerCaller limits the open links of one Grant.Caller; 0 means 16.
	MaxPerCaller int
	// Audit is told of every link made and every use of one; nil for none. It
	// is called from several goroutines and never gets a link.
	Audit func(Event)
}

// Grant says for whom a link is and how long it lasts.
type Grant struct {
	// Caller names who asked, for example issuer and subject. All of it
	// together is what MaxPerCaller counts; it goes to Audit as given.
	Caller []string
	// Until brings the end of the link forward, such as to the end of the
	// caller's token. Zero sets none. It is an end like that of TTL: what
	// began before it may run on.
	Until time.Time
	// TTL is how long the link lasts; 0 means TTL, 10 minutes.
	//
	// A request that began before the end may finish after it. An upload in
	// parts whose first part arrived before the end may also go on: each next
	// part, in order, within a minute of the one before. Nothing of a link
	// runs longer than an hour past its end.
	TTL time.Duration
}

// Download is a file the server gives out.
type Download struct {
	// Name is the file name offered to the caller. It may come from anywhere.
	Name string
	// Type is the media type; empty means application/octet-stream.
	Type string
	// Size is the exact length in bytes.
	Size int64
	// SHA256 is the hash in hex, empty if not known.
	SHA256 string
	// Open reads the file from offset on. It is called once per request.
	Open func(ctx context.Context, offset int64) (io.ReadCloser, error)
}

// Upload is a file the server takes.
type Upload struct {
	// Purpose says what the file is for; it goes to Audit.
	Purpose string
	// Name is the file's name; it goes to Audit.
	Name string
	// Limit is the largest size accepted, in bytes. It must be set.
	Limit int64
	// Size is the size the file must have; 0 if not known.
	Size int64
	// SHA256 is the hash in hex the file must have; empty if not known.
	SHA256 string
	// Create returns where one try of the upload is written. A try that fails
	// is aborted, and the next one calls Create again. ctx lasts as long as
	// the link: one try may take many requests.
	Create func(ctx context.Context) (Sink, error)
}

// Sink takes the bytes of one try of an upload. Exactly one of a successful
// Commit and Abort ends it; Abort also follows a Commit that failed. Nothing
// is committed unless every byte arrived and size and hash agree.
//
// A tool.LogText error from Write or Commit is also shown to the sender ("this
// type of file is not accepted"); of any other error the sender learns nothing.
type Sink interface {
	io.Writer
	// Commit keeps the file. reply is the answer to the sender, for example
	// the id of what was stored.
	Commit(ctx context.Context) (reply string, err error)
	// Abort drops what was written.
	Abort()
}

// The values of Event.
const (
	Made = "made"
	Used = "used"
	// Ended closes a link that was not used whole: it ran out of time, or the
	// Registry was closed. Each link made gets exactly one closing event,
	// either this or the Used one with Whole. It comes after the link's last
	// request has returned.
	Ended = "ended"

	Down = "download"
	Up   = "upload"

	ReasonComplete = "complete"      // the file went through; the link is used up
	ReasonPart     = "part"          // one part of an upload arrived
	ReasonBroken   = "broken"        // the connection broke or stalled
	ReasonBusy     = "busy"          // another request holds the link
	ReasonOrder    = "out of order"  // a part or a range that does not follow
	ReasonRequest  = "bad request"   // headers that do not fit
	ReasonTooLarge = "too large"     // over the limit
	ReasonSize     = "wrong size"    // not the expected size
	ReasonHash     = "wrong hash"    // not the expected SHA-256
	ReasonSource   = "source failed" // Open or reading from it failed
	ReasonSink     = "sink failed"   // Create, Write or Commit failed
	ReasonClosed   = "closed"        // the Registry was closed
	ReasonExpired  = "expired"       // the time ran out on a transfer going on
)

// Event is what Audit is told.
type Event struct {
	Type      string // Made, Used or Ended
	Number    string // names the link; not derived from its secret
	Direction string // Down or Up
	Caller    []string
	Purpose   string // uploads only
	Label     string // the file name, cleaned
	Size      int64  // the file's size; 0 if an upload does not say
	End       time.Time

	// Of a Used event; Bytes and Reason also of an Ended one.
	Bytes  int64  // moved by this request; Ended: by all requests together
	Whole  bool   // the whole file went through: the link is used up
	Reason string // a Reason constant; Ended: ReasonExpired or ReasonClosed
}

// Link is one link. Printing, logging or encoding it does not show the secret;
// only URL does.
type Link struct {
	Number string    `json:"number"`
	End    time.Time `json:"end"`
	// A func, so that fmt cannot print it even of a Link inside another type.
	url func() string
}

// URL is the link itself. Give it to the caller and to nobody else.
func (l Link) URL() string {
	if l.url == nil {
		return ""
	}
	return l.url()
}

// Format prints the link without its secret, whatever the verb.
func (l Link) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "link %s until %s", l.Number, l.End.UTC().Format(time.RFC3339))
}

// Registry holds the open links and serves them.
type Registry struct {
	base, prefix string
	maxAll       int
	maxCaller    int
	audit        func(Event)
	stall        time.Duration // also the grace between parts past the end
	overrun      time.Duration

	mu    sync.Mutex
	links map[[sha256.Size]byte]*link
	count map[string]int // open links per caller
	// running are the links a request holds, also those that left links.
	running map[*link]struct{}
	closed  bool
	work    sync.WaitGroup // requests and expiries that may still call a Sink
}

type link struct {
	id     [sha256.Size]byte
	number string
	caller []string
	key    string // the caller, for count
	end    time.Time
	down   *Download // exactly one of down and up
	up     *Upload
	ctx    context.Context // of the link, for Create and Commit
	cancel context.CancelFunc

	// Guarded by Registry.mu.
	timer *time.Timer
	busy  bool
	gone  bool   // used up or ended: no longer in links
	cut   func() // stops the running request
	// started: the first part of the running try was accepted before end, so
	// the upload may go on past it.
	started bool
	moved   time.Time // when a request that brought bytes last returned
	bytes   int64     // moved by the requests that have returned
	whole   bool      // the file went through

	// Owned by the request that made the link busy, and by whoever ends a
	// link that is not.
	sent  int64 // download: the first sent bytes went out
	sink  Sink
	sum   hash.Hash
	pos   int64 // upload: bytes in sink
	total int64 // upload in parts: the size the parts announce
}

// New returns a Registry.
func New(cfg Config) (*Registry, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("transfer: BaseURL must be an http(s) URL with a host and no query")
	}
	if cfg.MaxLinks < 0 || cfg.MaxPerCaller < 0 {
		return nil, errors.New("transfer: a limit is negative")
	}
	r := &Registry{
		base:      strings.TrimRight(cfg.BaseURL, "/"),
		prefix:    strings.TrimRight(u.Path, "/") + "/",
		maxAll:    cfg.MaxLinks,
		maxCaller: cfg.MaxPerCaller,
		audit:     cfg.Audit,
		stall:     time.Minute,
		overrun:   overrun,
		links:     map[[sha256.Size]byte]*link{},
		count:     map[string]int{},
		running:   map[*link]struct{}{},
	}
	if r.maxAll == 0 {
		r.maxAll = maxLinks
	}
	if r.maxCaller == 0 {
		r.maxCaller = maxPerCaller
	}
	return r, nil
}

// Download makes a link from which d can be fetched once.
func (r *Registry) Download(g Grant, d Download) (Link, error) {
	sum, err := hexSum(d.SHA256)
	if err != nil {
		return Link{}, err
	}
	d.SHA256 = sum
	if d.Open == nil || d.Size < 0 {
		return Link{}, errors.New("transfer: a download needs Open and a size")
	}
	return r.add(g, &link{down: &d})
}

// Upload makes a link to which one file can be sent once.
func (r *Registry) Upload(g Grant, u Upload) (Link, error) {
	sum, err := hexSum(u.SHA256)
	if err != nil {
		return Link{}, err
	}
	u.SHA256 = sum
	if u.Create == nil || u.Limit <= 0 || u.Size < 0 || u.Size > u.Limit {
		return Link{}, errors.New("transfer: an upload needs Create, a limit, and a size within it")
	}
	return r.add(g, &link{up: &u})
}

func hexSum(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if b, err := hex.DecodeString(s); err != nil || len(b) != sha256.Size {
		return "", errors.New("transfer: SHA256 is not 64 hex characters")
	}
	return strings.ToLower(s), nil
}

func (r *Registry) add(g Grant, l *link) (Link, error) {
	now := time.Now()
	ttl := g.TTL
	if ttl == 0 {
		ttl = TTL
	}
	if ttl < 0 {
		return Link{}, errors.New("transfer: the TTL is negative")
	}
	end := now.Add(ttl)
	if !g.Until.IsZero() && g.Until.Before(end) {
		end = g.Until
	}
	if !end.After(now) {
		return Link{}, ErrEnded
	}

	var secret [32]byte
	var number [8]byte
	_, _ = rand.Read(secret[:]) // never fails; the program stops if it could
	_, _ = rand.Read(number[:])
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	l.id = sha256.Sum256([]byte(token))
	l.number = hex.EncodeToString(number[:])
	l.caller = slices.Clone(g.Caller)
	l.key = fmt.Sprintf("%q", g.Caller)
	l.end = end
	l.ctx, l.cancel = context.WithCancel(context.Background())

	r.mu.Lock()
	var err error
	switch {
	case r.closed:
		err = ErrClosed
	case len(r.links) >= r.maxAll:
		err = ErrTooMany
	case r.count[l.key] >= r.maxCaller:
		err = ErrCallerTooMany
	default:
		r.links[l.id] = l
		r.count[l.key]++
		l.timer = time.AfterFunc(end.Sub(now), func() { r.expire(l) })
	}
	r.mu.Unlock()
	if err != nil {
		l.cancel()
		return Link{}, err
	}

	r.tell(l, Event{Type: Made})
	full := r.base + "/" + token
	return Link{Number: l.number, End: end, url: func() string { return full }}, nil
}

func (r *Registry) tell(l *link, e Event) {
	if r.audit == nil {
		return
	}
	e.Number, e.Caller, e.End = l.number, slices.Clone(l.caller), l.end
	if l.down != nil {
		e.Direction, e.Label, e.Size = Down, tool.Line(l.down.Name), l.down.Size
	} else {
		e.Direction, e.Label, e.Size, e.Purpose = Up, tool.Line(l.up.Name), l.up.Size, l.up.Purpose
	}
	r.audit(e)
}

// remove takes l out of the registry. The caller holds r.mu.
func (r *Registry) remove(l *link) {
	if l.gone {
		return
	}
	l.gone = true
	l.timer.Stop()
	delete(r.links, l.id)
	if r.count[l.key]--; r.count[l.key] == 0 {
		delete(r.count, l.key)
	}
}

// last is when nothing of l may run any more.
func (r *Registry) last(l *link) time.Time { return l.end.Add(r.overrun) }

// until is when l, held by no request, leaves the registry: at its end, or
// later while an upload in parts keeps moving. The caller holds r.mu.
func (r *Registry) until(l *link) time.Time {
	next := l.moved.Add(r.stall)
	switch {
	case !l.started || next.Before(l.end):
		return l.end
	case next.After(r.last(l)):
		return r.last(l)
	}
	return next
}

// expire is the link's timer: it frees the place of an ended link. A request
// that already runs goes on, and drops the link's state when it returns; one
// of an upload that may go on keeps the place, and sets the timer anew.
func (r *Registry) expire(l *link) {
	r.mu.Lock()
	if l.gone || l.busy && l.started {
		r.mu.Unlock()
		return
	}
	idle := !l.busy
	if idle {
		if d := time.Until(r.until(l)); d > 0 {
			l.timer.Reset(d)
			r.mu.Unlock()
			return
		}
		r.work.Add(1)
	}
	dies := idle && l.started
	r.remove(l)
	r.mu.Unlock()
	if !idle {
		return
	}
	defer r.work.Done()
	if dies {
		r.tell(l, Event{Type: Used, Reason: ReasonExpired})
	}
	r.finish(l, ReasonExpired)
}

// finish drops what a gone link holds and, unless the file went through, tells
// Audit that the link ended. It is called once for each link, when no request
// holds it any more.
func (r *Registry) finish(l *link, why string) {
	l.discard()
	if !l.whole {
		r.tell(l, Event{Type: Ended, Bytes: l.bytes, Reason: why})
	}
}

// discard drops what a gone link still holds.
func (l *link) discard() {
	l.abort()
	l.cancel()
}

// abort drops the running try of an upload.
func (l *link) abort() {
	sink := l.sink
	l.sink, l.sum, l.pos, l.total = nil, nil, 0, 0
	if sink != nil {
		sink.Abort()
	}
}

// Close ends every link at once, cuts the requests in flight and waits until
// their sinks are done with. Do not call it from a Sink or from Audit.
func (r *Registry) Close() {
	r.mu.Lock()
	r.closed = true
	var idle []*link
	for l := range r.running {
		l.cut()
		l.cancel()
	}
	for _, l := range r.links {
		if !l.busy {
			idle = append(idle, l)
		}
		r.remove(l)
	}
	r.mu.Unlock()
	for _, l := range idle {
		r.finish(l, ReasonClosed)
	}
	r.work.Wait()
}
