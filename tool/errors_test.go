package tool

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
)

type pgErr struct{}

func (pgErr) Error() string    { return `duplicate key "secret-value"` }
func (pgErr) SQLState() string { return "23505" }

type statusErr struct{}

func (statusErr) Error() string   { return "GET /x: 404: secret-body" }
func (statusErr) HTTPStatus() int { return 404 }

type libErr struct{}

func (libErr) Error() string { return "NO [AUTHENTICATIONFAILED] secret-user rejected" }

func TestReason(t *testing.T) {
	ip := &net.TCPAddr{IP: net.ParseIP("10.9.8.7"), Port: 993}
	refused := &net.OpError{Op: "dial", Net: "tcp", Addr: ip, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	noHost := &net.DNSError{Err: "no such host", Name: "secret-host.internal", Server: "10.0.0.10:53", IsNotFound: true}
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{refused, "dial: connection refused"},
		{&url.Error{Op: "Get", URL: "https://secret-host/p?token=1", Err: refused}, "dial: connection refused"},
		{&net.OpError{Op: "dial", Net: "tcp", Err: noHost}, "dns lookup: no such host"},
		{&url.Error{Op: "Get", URL: "https://secret-host", Err: &tls.CertificateVerificationError{
			Err: x509.HostnameError{Host: "secret-host", Certificate: &x509.Certificate{}},
		}}, "tls: certificate not accepted"},
		{&fs.PathError{Op: "open", Path: "/home/secret-user/x", Err: syscall.ENOENT}, "open: no such file or directory"},
		{&fs.PathError{Op: "open", Path: "secret-path", Err: fs.ErrNotExist}, "open: file does not exist"},
		{fmt.Errorf("secret-chat: %w", context.DeadlineExceeded), "deadline exceeded"},
		{context.Canceled, "canceled"},
		{fmt.Errorf("read from secret-host: %w", io.ErrUnexpectedEOF), "connection or input ended early"},
		{fmt.Errorf("insert secret-value: %w", pgErr{}), "postgres error 23505"},
		{statusErr{}, "upstream status 404"},
		{fmt.Errorf("chat secret-name: %w", LogText("chat is not synced")), "chat is not synced"},
		{fmt.Errorf("login secret-user@secret-host: %w", libErr{}), "error not described (tool.libErr)"},
		{errors.New("password of secret-user is wrong"), "error not described (*errors.errorString)"},
		{errors.Join(errors.New("secret-a"), errors.New("secret-b")), "error not described (*errors.joinError)"},
	} {
		if got := Reason(c.err); got != c.want {
			t.Errorf("Reason(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

// A real failed connect and a real missing file, not hand-built ones.
func TestReasonOfRealErrors(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	_, err = net.Dial("tcp", addr)
	if got := Reason(err); got != "dial: connection refused" {
		t.Errorf("closed port: %q", got)
	}
	_, err = os.ReadFile("/nonexistent/secret-user/file")
	if got := Reason(err); got != "open: no such file or directory" {
		t.Errorf("missing file: %q", got)
	}
}

func TestFailShowsTheClientOnlyTheMessage(t *testing.T) {
	var logged bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logged, nil))
	err := Fail(t.Context(), log, "search", "the store is unavailable",
		errors.New("dial secret-host as secret-user"), "account", "main")
	if err.Error() != "the store is unavailable" || errors.Unwrap(err) != nil {
		t.Fatalf("client gets %q", err)
	}
	out := logged.String()
	if strings.Contains(out, "secret") || !strings.Contains(out, `"tool":"search"`) || !strings.Contains(out, `"account":"main"`) {
		t.Fatalf("log: %s", out)
	}
}

func TestAnnotations(t *testing.T) {
	if a := ReadOnly(); !a.ReadOnlyHint || !a.IdempotentHint {
		t.Errorf("ReadOnly: %+v", a)
	}
	// Destructive is true when unset in MCP, so it must be set.
	if a := Writes(); a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint || !a.IdempotentHint {
		t.Errorf("Writes: %+v", a)
	}
	if a := Creates(); a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint || a.IdempotentHint {
		t.Errorf("Creates: %+v", a)
	}
}
