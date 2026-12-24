package tool

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"strconv"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Fail logs the reason and returns the fixed message for the client. Errors of
// a database, a network, a file system or a remote service carry hosts, paths
// and user names, which neither a tool result nor a log line should. msg is
// written by the programmer, never built from err; attrs are logged as given.
func Fail(ctx context.Context, log *slog.Logger, tool, msg string, err error, attrs ...any) error {
	log.WarnContext(ctx, "tool failed", append([]any{"tool", tool, "msg", msg, "error", Reason(err)}, attrs...)...)
	return errors.New(msg)
}

// LogText is an error whose text holds no data and may be logged: declare a
// server's own fixed errors with it, so that the log names them.
//
//	const errNotSynced = tool.LogText("chat is not synced")
type LogText string

func (t LogText) Error() string { return string(t) }

// Reason is what may be logged about err. It never is err.Error(): that is
// written by whoever failed, and quotes hosts (connect errors), paths, user
// names (login errors), refused values (PostgreSQL) or the body of an answer.
// So Reason says only what it can tell from the error's type, and names the
// type of what it does not know.
func Reason(err error) string {
	if err == nil {
		return ""
	}
	var (
		text   LogText
		pg     interface{ SQLState() string }
		status interface{ HTTPStatus() int }
		dns    *net.DNSError
		cert   *tls.CertificateVerificationError
		errno  syscall.Errno
		op     *net.OpError
		path   *fs.PathError
		netErr net.Error
	)
	// The step that failed ("dial", "open") is a word of the standard library.
	step := ""
	if errors.As(err, &op) {
		step = op.Op + ": "
	} else if errors.As(err, &path) {
		step = path.Op + ": "
	}
	switch {
	case errors.As(err, &text):
		return string(text)
	case errors.As(err, &pg) && pg.SQLState() != "":
		return "postgres error " + pg.SQLState()
	case errors.As(err, &status):
		return "upstream status " + strconv.Itoa(status.HTTPStatus())
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.As(err, &dns):
		switch {
		case dns.IsNotFound:
			return "dns lookup: no such host"
		case dns.IsTimeout:
			return "dns lookup: timeout"
		}
		return "dns lookup failed"
	case errors.As(err, &cert):
		return "tls: certificate not accepted"
	case errors.As(err, &errno):
		return step + errno.Error()
	case errors.Is(err, fs.ErrNotExist):
		return step + "file does not exist"
	case errors.Is(err, fs.ErrPermission):
		return step + "permission denied"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return step + "connection or input ended early"
	case errors.Is(err, net.ErrClosed):
		return step + "connection closed"
	case errors.As(err, &netErr) && netErr.Timeout():
		return step + "timeout"
	}
	// %w wrappers of fmt say nothing; the type under them does.
	for fmt.Sprintf("%T", err) == "*fmt.wrapError" && errors.Unwrap(err) != nil {
		err = errors.Unwrap(err)
	}
	return step + fmt.Sprintf("error not described (%T)", err)
}

// ReadOnly annotates a tool that changes nothing.
func ReadOnly() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
}

// Writes annotates a tool that changes something and may replace what was
// there.
func Writes() *mcp.ToolAnnotations {
	yes := true
	return &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true}
}

// Creates annotates a tool that adds something: it destroys nothing, and
// calling it twice makes two.
func Creates() *mcp.ToolAnnotations {
	no := false
	return &mcp.ToolAnnotations{DestructiveHint: &no}
}
