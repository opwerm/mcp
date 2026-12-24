package upstream_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/opwerm/mcp/tool"
	"github.com/opwerm/mcp/upstream"
)

func TestDo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/api/echo":
			_, _ = io.WriteString(w, `{"got":"`+r.Method+" "+r.URL.RawQuery+" "+r.Header.Get("Authorization")+
				" "+r.Header.Get("Content-Type")+" "+strings.ReplaceAll(string(b), `"`, "'")+`"}`)
		case "/api/gone":
			w.WriteHeader(http.StatusNoContent)
		case "/api/empty":
		case "/api/html":
			_, _ = io.WriteString(w, "<html>")
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "name is taken "+strings.Repeat("x", 5000))
		}
	}))
	t.Cleanup(srv.Close)
	c := upstream.Client{Base: srv.URL + "/api/", Authorization: "Token t"}

	var out struct{ Got string }
	if err := c.Do(t.Context(), "POST", "/echo", url.Values{"a": {"b c"}}, map[string]int{"n": 1}, &out); err != nil {
		t.Fatal(err)
	}
	if want := "POST a=b+c Token t application/json {'n':1}"; out.Got != want {
		t.Fatalf("sent %q, want %q", out.Got, want)
	}
	for _, path := range []string{"/gone", "/empty"} {
		if err := c.Do(t.Context(), "DELETE", path, nil, nil, &out); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	if err := c.Do(t.Context(), "GET", "/html", nil, nil, &out); err == nil {
		t.Error("an HTML answer was accepted")
	}

	err := c.Do(t.Context(), "GET", "/no", nil, nil, &out)
	var se *upstream.StatusError
	if !errors.As(err, &se) || se.Code != 400 || len(se.Body) > 512 || !strings.HasPrefix(se.Body, "name is taken") {
		t.Fatalf("got %v", err)
	}
	if got := tool.Reason(err); got != "upstream status 400" {
		t.Fatalf("logged %q", got)
	}

	srv.Close()
	err = c.Do(t.Context(), "GET", "/echo", nil, nil, &out)
	if got := tool.Reason(err); err == nil || got != "dial: connection refused" {
		t.Fatalf("server down: %q (%v)", got, err)
	}
}
