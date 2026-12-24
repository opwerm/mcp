package secretfile_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opwerm/mcp/secretfile"
)

func file(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRead(t *testing.T) {
	if got, err := secretfile.Read(file(t, "  tok en\r\n\n")); err != nil || got != "tok en" {
		t.Fatalf("%q %v", got, err)
	}
	for name, p := range map[string]string{
		"no path": "", "empty": file(t, ""), "only space": file(t, " \n\t"),
		"a directory": t.TempDir(), "too large": file(t, strings.Repeat("hunter2", 1<<18)),
	} {
		got, err := secretfile.Read(p)
		if err == nil || got != "" {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error quotes the content", name)
		}
	}
	if _, err := secretfile.Read(filepath.Join(t.TempDir(), "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("absent: %v", err)
	}
}
