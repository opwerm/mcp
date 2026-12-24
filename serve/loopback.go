// Package serve runs the HTTP side of an MCP server that sits behind an
// authenticating proxy: the loopback guard, the MCP endpoints, the ops
// listener, a graceful stop, and the process logger.
package serve

import (
	"fmt"
	"net"
)

// RequireLoopback refuses a listen address that is not loopback.
//
// The MCP listener checks no token: the proxy containers in the same pod do,
// and reach it on 127.0.0.1. An empty host (":8081"), 0.0.0.0, a pod IP or a
// name other than localhost would publish the data to whatever can route to
// the pod, so the check is on the address, at start, and the default is to
// refuse.
func RequireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("listen address %q is not a loopback address: this server checks no token, "+
		"so it listens on 127.0.0.1 behind an authenticating proxy", addr)
}
