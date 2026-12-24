# mcp

What our MCP servers share (Telegram and mail; NetBox and HomeBox later). Each
server runs over streamable HTTP behind an authenticating proxy in the same
pod and checks no token itself.

| Package | For |
|---|---|
| `serve` | loopback guard, MCP endpoints (stateless), `/healthz` and `/readyz`, listeners with a graceful stop, JSON logger |
| `tool` | cleaning and fencing third-party text, errors safe to return and to log, paging cursors, tool annotations |
| `secretfile` | secrets from files, never from flags or the environment |
| `upstream` | client of a JSON API behind one token |
| `mcptest` | calling a server's tools from a test; checking it survives a restart |
| `charts/mcp-lib` | Helm library chart: proxy container, probes, Service, NetworkPolicy, HTTPRoute |

## A server

```go
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/opwerm/mcp/serve"
	"github.com/opwerm/mcp/tool"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := serve.Logger(os.Stderr)
	const addr = "127.0.0.1:8081"
	if err := serve.RequireLoopback(addr); err != nil {
		log.Error(err.Error())
		os.Exit(1)
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "notes", Version: "0"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "read_note", Description: "The newest note.", Annotations: tool.ReadOnly()},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, map[string]string, error) {
			b, err := os.ReadFile("note.txt") // written by somebody else
			if err != nil {
				return nil, nil, tool.Fail(ctx, log, "read_note", "the note cannot be read", err)
			}
			f := tool.NewFence()
			return nil, map[string]string{"notice": f.Notice(), "untrusted": f.Wrap(string(b))}, nil
		})
	if err := serve.Run(ctx, log, 20*time.Second,
		serve.Listener{Name: "mcp", Addr: addr, Handler: serve.MCP(log, serve.Endpoint{Path: "/mcp", Server: s})},
		serve.Listener{Name: "ops", Addr: ":9090", Handler: serve.Ops(log, nil)},
	); err != nil {
		log.Error(tool.Reason(err))
		os.Exit(1)
	}
}
```

## Rules that the code cannot enforce

- Return errors from a tool through `tool.Fail`. The SDK sends any other
  error's text to the client.
- The message of `Fail` and its extra attributes are logged and sent as given:
  never build them from outside data.
- `Reason` hides the text of errors it does not know. Declare your own fixed
  errors as `tool.LogText` to see them in the log. For a library's error
  codes, pass the code as an attribute
  (`tool.Fail(..., err, "code", connect.CodeOf(err).String())`).
- Every name and text from outside goes through `tool.Line` or `Fence.Wrap`.
- A cursor is not signed. Put into it only a position the caller may choose.

## The chart library

Put it in the chart's `charts/` as a dependency. Each template file in
`charts/mcp-lib/templates` says what it takes. `charts/testdata` holds three
whole charts written with it; the test renders them and compares the objects
with what the present mail, NetBox and HomeBox charts render
(`charts/chart_test.go` lists the differences).

The library is not published anywhere yet.

## Work

`just check` (in devbox): format, vet, lint, tests, chart.
