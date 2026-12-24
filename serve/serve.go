package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opwerm/mcp/tool"
)

// Logger is the process logger: JSON lines on w. It also becomes the default
// of slog and of the standard log package, so no library writes text lines
// beside the JSON ones.
func Logger(w io.Writer) *slog.Logger {
	log := slog.New(slog.NewJSONHandler(w, nil))
	slog.SetDefault(log)
	return log
}

// Endpoint is one tool set on one path of the MCP listener.
type Endpoint struct {
	Path   string
	Server *mcp.Server
}

// MCP serves each endpoint on its path and below, and nothing else.
//
// The split between tool sets holds because each proxy forwards only its own
// resource's prefix to exactly one of these paths, after checking the token's
// audience for that resource alone. Nothing here looks at a token.
//
// Stateless on purpose: a session held in this process dies with it, and a
// client that gets "session not found" after a rollout may give up on the
// server until a person reconnects it.
func MCP(log *slog.Logger, endpoints ...Endpoint) *http.ServeMux {
	mux := http.NewServeMux()
	for _, ep := range endpoints {
		h := mcp.NewStreamableHTTPHandler(
			func(*http.Request) *mcp.Server { return ep.Server },
			&mcp.StreamableHTTPOptions{Stateless: true, Logger: log})
		mux.Handle(ep.Path, h)
		mux.Handle(ep.Path+"/", h)
	}
	return mux
}

// readyTimeout bounds one readiness check.
const readyTimeout = 2 * time.Second

// Ops is the handler of the ops listener: /healthz and /readyz, for the
// kubelet, and nothing of MCP.
//
// /healthz is liveness: the process answers. It asks nobody else, because a
// restart does not repair a dependency. /readyz calls ready, which should
// fail only when no tool could work; nil means always ready. Its error is
// logged through tool.Reason.
func Ops(log *slog.Logger, ready func(context.Context) error) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		if ready != nil {
			if err := ready(ctx); err != nil {
				log.Warn("not ready", "error", tool.Reason(err))
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	return mux
}

// Listener is one HTTP listener with one job.
type Listener struct {
	Name    string
	Addr    string
	Handler http.Handler
}

// Run serves every listener until ctx ends or one of them fails. Then it stops
// accepting, gives requests in flight at most grace to finish, and returns.
//
// All addresses are bound before any traffic is accepted, so a bad address is
// an error of the whole process and never a pod that looks healthy.
func Run(ctx context.Context, log *slog.Logger, grace time.Duration, listeners ...Listener) error {
	servers := make([]*http.Server, 0, len(listeners))
	bound := make([]net.Listener, 0, len(listeners))
	for _, l := range listeners {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", l.Addr)
		if err != nil {
			for _, b := range bound {
				_ = b.Close()
			}
			return fmt.Errorf("%s listener: %w", l.Name, err)
		}
		bound = append(bound, ln)
		servers = append(servers, &http.Server{Handler: l.Handler, ReadHeaderTimeout: 10 * time.Second})
		log.Info("listening", "listener", l.Name, "addr", ln.Addr().String())
	}

	failed := make(chan error, len(servers))
	for i, srv := range servers {
		go func() {
			if err := srv.Serve(bound[i]); !errors.Is(err, http.ErrServerClosed) {
				failed <- fmt.Errorf("%s listener: %w", listeners[i].Name, err)
			}
		}()
	}

	var first error
	select {
	case <-ctx.Done():
	case first = <-failed:
	}

	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	// All at once: one after another, the later listeners would still accept
	// requests while the first one drains.
	var wg sync.WaitGroup
	for i, srv := range servers {
		wg.Go(func() {
			if err := srv.Shutdown(shutdown); err != nil {
				log.Warn("requests did not finish in time; closing them", "listener", listeners[i].Name)
				_ = srv.Close()
			}
		})
	}
	wg.Wait()
	return first
}
