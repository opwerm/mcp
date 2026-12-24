// Package secretfile reads secrets from files, so that they are never flags,
// environment variables or values: those show up in process lists, manifests
// and crash reports.
package secretfile

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// maxSize is far above any secret; a larger file is the wrong file.
const maxSize = 1 << 20

// Read returns the content of the file without surrounding white space. The
// error names the file and never its content.
func Read(path string) (string, error) {
	if path == "" {
		return "", errors.New("secret file: no path given")
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("secret file: %w", err)
	}
	if st.Size() > maxSize {
		return "", fmt.Errorf("secret file %s: larger than %d bytes", path, maxSize)
	}
	b, err := os.ReadFile(path) //nolint:gosec // the path is the operator's own setting
	if err != nil {
		return "", fmt.Errorf("secret file: %w", err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("secret file %s is empty", path)
	}
	return s, nil
}
