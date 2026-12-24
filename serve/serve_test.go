package serve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opwerm/mcp/mcptest"
	"github.com/opwerm/mcp/serve"
)

func TestRequireLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:8081":          true,
		"127.1.2.3:8081":          true,
		"[::1]:8081":              true,
		"[::ffff:127.0.0.1]:8081": true,
		"localhost:8081":          true,
		"":                        false,
		"127.0.0.1":               false,
		":8081":                   false,
		"0.0.0.0:8081":            false,
		"[::]:8081":               false,
		"[::ffff:0.0.0.0]:8081":   false,
		"10.1.2.3:8081":           false,
		"[fe80::1%eth0]:8081":     false,
		"0:8081":                  false,
		"127.1:8081":              false,
		"LOCALHOST:8081":          false,
		"localhost.example:8081":  false,
		"server:8081":             false,
	} {
		if err := serve.RequireLoopback(addr); (err == nil) != ok {
			t.Errorf("RequireLoopback(%q) = %v, want accepted=%v", addr, err, ok)
		}
	}
}

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

func server(tool string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "s", Version: "0"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: tool, Description: tool},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	return s
}

func status(t *testing.T, h http.Handler, path string) int {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code
}

func TestMCPServesEachEndpointOnItsOwnPathOnly(t *testing.T) {
	mux := serve.MCP(quiet(), serve.Endpoint{Path: "/mcp", Server: server("read")},
		serve.Endpoint{Path: "/mcp-admin", Server: server("write")})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	for path, tool := range map[string]string{"/mcp": "read", "/mcp/": "read", "/mcp-admin": "write"} {
		tools := mcptest.Connect(t, srv.URL+path).Tools()
		if len(tools) != 1 || tools[tool] == nil {
			t.Errorf("%s serves %v, want %s", path, tools, tool)
		}
	}
	for _, path := range []string{"/", "/healthz", "/mcp-adminx", "/.well-known/oauth-protected-resource"} {
		if got := status(t, mux, path); got != http.StatusNotFound {
			t.Errorf("%s: %d", path, got)
		}
	}
}

func TestMCPIsStateless(t *testing.T) {
	mcptest.SurvivesRestart(t, "/mcp", func() http.Handler {
		return serve.MCP(quiet(), serve.Endpoint{Path: "/mcp", Server: server("read")})
	})
}

func TestOps(t *testing.T) {
	var logged bytes.Buffer
	var fail error
	ops := serve.Ops(slog.New(slog.NewJSONHandler(&logged, nil)), func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("readiness check has no deadline")
		}
		return fail
	})
	if status(t, ops, "/healthz") != 200 || status(t, ops, "/readyz") != 200 || status(t, ops, "/mcp") != 404 {
		t.Fatal("wrong answers while ready")
	}
	fail = errors.New("dial secret-host as secret-user")
	if status(t, ops, "/readyz") != 503 || status(t, ops, "/healthz") != 200 {
		t.Fatal("not ready must not mean not alive")
	}
	if strings.Contains(logged.String(), "secret") {
		t.Fatalf("log: %s", logged.String())
	}
	if status(t, serve.Ops(quiet(), nil), "/readyz") != 200 {
		t.Fatal("nil ready")
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

// get retries until the listener is up.
func get(t *testing.T, url string) (string, error) {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	var err error
	for range 200 {
		var r *http.Response
		if r, err = c.Get(url); err == nil {
			defer func() { _ = r.Body.Close() }()
			b, err := io.ReadAll(r.Body)
			return string(b), err
		}
		if !strings.Contains(err.Error(), "refused") {
			return "", err
		}
		time.Sleep(5 * time.Millisecond)
	}
	return "", err
}

type slow struct {
	entered, release chan struct{}
	once             sync.Once
}

func (s *slow) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	_, _ = io.WriteString(w, "done")
}

// run starts two listeners and one request that hangs on the first.
func run(t *testing.T, grace time.Duration) (s *slow, second string, stop func(), ran <-chan error, answer <-chan error) {
	t.Helper()
	s = &slow{entered: make(chan struct{}), release: make(chan struct{})}
	a, b := freeAddr(t), freeAddr(t)
	ctx, cancel := context.WithCancel(t.Context())
	done, got := make(chan error, 1), make(chan error, 1)
	go func() {
		done <- serve.Run(ctx, quiet(), grace, serve.Listener{Name: "slow", Addr: a, Handler: s},
			serve.Listener{Name: "other", Addr: b, Handler: serve.Ops(quiet(), nil)})
	}()
	if _, err := get(t, "http://"+b+"/healthz"); err != nil {
		t.Fatal(err)
	}
	go func() {
		body, err := get(t, "http://"+a)
		if err == nil && body != "done" {
			err = errors.New("body " + body)
		}
		got <- err
	}()
	<-s.entered
	return s, b, cancel, done, got
}

func wait(t *testing.T, c <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-c:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not happen", what)
		return nil
	}
}

func TestRunLetsARequestFinishAndStopsAccepting(t *testing.T) {
	s, other, stop, ran, answer := run(t, time.Minute)
	stop()
	// The second listener must close while the first still drains.
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.Dial("tcp", other)
		if err != nil {
			break
		}
		_ = c.Close()
		if time.Now().After(deadline) {
			t.Fatal("the second listener still accepts")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case err := <-ran:
		t.Fatalf("Run returned with a request in flight: %v", err)
	default:
	}
	close(s.release)
	if err := wait(t, answer, "the answer"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, ran, "return"); err != nil {
		t.Fatal(err)
	}
}

func TestRunStopsWithinTheGraceTime(t *testing.T) {
	s, _, stop, ran, answer := run(t, 100*time.Millisecond)
	defer close(s.release)
	start := time.Now()
	stop()
	if err := wait(t, ran, "return"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stop took %s", d)
	}
	if err := wait(t, answer, "the cut connection"); err == nil {
		t.Fatal("the hanging request was answered")
	}
}

func TestRunFailsAsAWholeOnABadAddress(t *testing.T) {
	a := freeAddr(t)
	err := serve.Run(t.Context(), quiet(), time.Second,
		serve.Listener{Name: "mcp", Addr: a}, serve.Listener{Name: "ops", Addr: "127.0.0.1:notaport"})
	if err == nil || !strings.HasPrefix(err.Error(), "ops listener") {
		t.Fatalf("got %v", err)
	}
	ln, err := net.Listen("tcp", a)
	if err != nil {
		t.Fatalf("the first listener was left bound: %v", err)
	}
	_ = ln.Close()
}

func TestLoggerWritesJSONAlsoForTheStandardLog(t *testing.T) {
	prevSlog, prevOut, prevFlags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(prevSlog)
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	log.SetOutput(os.Stderr)
	var b bytes.Buffer
	serve.Logger(&b).Info("one")
	log.Print("two")
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %q", b.String())
	}
	for _, l := range lines {
		if !json.Valid([]byte(l)) {
			t.Errorf("not JSON: %s", l)
		}
	}
}
