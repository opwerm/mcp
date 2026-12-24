package tool

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Fail logs the reason and returns the fixed message for the client. Errors of
// a database, a network or a file system carry hosts, paths and user names,
// which a tool result must not.
func Fail(ctx context.Context, log *slog.Logger, tool, msg string, err error, attrs ...any) error {
	log.WarnContext(ctx, "tool failed", append([]any{"tool", tool, "msg", msg, "error", Reason(err)}, attrs...)...)
	return errors.New(msg)
}

// Reason is the text of err that may be logged. A PostgreSQL error is reduced
// to its SQLSTATE code: its message can quote the value that was refused.
func Reason(err error) string {
	if err == nil {
		return ""
	}
	var pg interface{ SQLState() string }
	if errors.As(err, &pg) && pg.SQLState() != "" {
		return "postgres error " + pg.SQLState()
	}
	return err.Error()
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
