package tool

import (
	"encoding/base64"
	"strings"
	"testing"
)

type pos struct {
	At int64  `json:"at"`
	ID string `json:"id"`
}

func TestCursor(t *testing.T) {
	q := map[string]any{"q": "x", "chat": 1}
	c, err := EncodeCursor(q, pos{5, "a"})
	if err != nil {
		t.Fatal(err)
	}
	var p pos
	if ok, err := DecodeCursor(c, map[string]any{"chat": 1, "q": "x"}, &p); !ok || err != nil || p != (pos{5, "a"}) {
		t.Fatalf("round trip: %v %v %+v", ok, err, p)
	}
	p = pos{9, "keep"}
	if ok, err := DecodeCursor("", q, &p); ok || err != nil || p != (pos{9, "keep"}) {
		t.Fatalf("first page: %v %v %+v", ok, err, p)
	}
	if _, err := DecodeCursor(c, map[string]any{"q": "y", "chat": 1}, &p); err == nil || !strings.Contains(err.Error(), "another query") {
		t.Fatalf("other query: %v", err)
	}
}

func TestCursorRefusesWhatItDidNotMake(t *testing.T) {
	good, _ := EncodeCursor("q", pos{1, "a"})
	enc := base64.RawURLEncoding.EncodeToString
	b, _ := base64.RawURLEncoding.DecodeString(good)
	key, _, _ := strings.Cut(string(b), `,"p":`)
	for name, c := range map[string]string{
		"not base64":         "!!!",
		"not JSON":           enc([]byte("hello")),
		"cut off":            good[:len(good)/2],
		"empty object":       enc([]byte("{}")),
		"no position":        enc([]byte(key + "}")),
		"wrong position":     enc([]byte(key + `,"p":"text"}`)),
		"too long":           strings.Repeat("A", maxCursor+1),
		"padded base64 form": good + "==",
	} {
		var p pos
		if ok, err := DecodeCursor(c, "q", &p); ok || err == nil {
			t.Errorf("%s: accepted (%v, %v)", name, ok, err)
		}
	}
}

func TestCursorIsNeverLongerThanDecodeTakes(t *testing.T) {
	if c, err := EncodeCursor("q", strings.Repeat("x", maxCursor)); err == nil {
		t.Fatalf("handed out %d characters", len(c))
	}
}
