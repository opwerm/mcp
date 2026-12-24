package tool

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

// maxCursor is far above any position; a longer one is not ours.
const maxCursor = 4096

type cursor struct {
	Query []byte          `json:"q"`
	Pos   json.RawMessage `json:"p"`
}

// EncodeCursor makes an opaque cursor: a position in the results of one query.
// The position is a key (a time and an id), never an offset, so a page does
// not shift when rows arrive. query is everything that selects and orders the
// results; the cursor works for that query alone.
func EncodeCursor(query, pos any) (string, error) {
	key, err := cursorKey(query)
	if err != nil {
		return "", err
	}
	p, err := json.Marshal(pos)
	if err != nil {
		return "", fmt.Errorf("cursor position: %w", err)
	}
	b, err := json.Marshal(cursor{Query: key, Pos: p})
	if err != nil {
		return "", fmt.Errorf("cursor: %w", err)
	}
	c := base64.RawURLEncoding.EncodeToString(b)
	// Better to fail here than to hand out a cursor DecodeCursor refuses.
	if len(c) > maxCursor {
		return "", fmt.Errorf("cursor: position is %d characters encoded, more than %d", len(c), maxCursor)
	}
	return c, nil
}

// DecodeCursor reads a cursor of the same query into pos. An empty cursor is
// the first page: it leaves pos alone and returns false.
func DecodeCursor(c string, query, pos any) (bool, error) {
	if c == "" {
		return false, nil
	}
	bad := errors.New("invalid cursor: pass next_cursor exactly as it was returned")
	if len(c) > maxCursor {
		return false, bad
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return false, bad
	}
	var d cursor
	if json.Unmarshal(b, &d) != nil {
		return false, bad
	}
	key, err := cursorKey(query)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(d.Query, key) {
		return false, errors.New("the cursor belongs to another query: repeat the query without a cursor")
	}
	if json.Unmarshal(d.Pos, pos) != nil {
		return false, bad
	}
	return true, nil
}

func cursorKey(query any) ([]byte, error) {
	b, err := json.Marshal(query)
	if err != nil {
		return nil, fmt.Errorf("cursor query: %w", err)
	}
	h := sha256.Sum256(b)
	return h[:8], nil
}
