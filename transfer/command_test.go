package transfer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

var hostile = []string{
	`plain.txt`,
	`it's.txt`,
	`'; touch pwned; '`,
	`$(touch pwned)`,
	"`touch pwned`",
	`${HOME} and "quotes" \ back`,
	"two\nlines; touch pwned",
	"\n$(touch pwned)\n",
	`-rf`,
	`-`,
	`--output=pwned`,
	`@pwned`,
	`a;b&c|d>pwned<e`,
	`*?[a-z]{1,2}~`,
	`#1`,
	`отчёт за год.pdf`,
}

// run runs script with a curl that only prints its arguments and, for an
// upload, what it got on standard input.
func run(t *testing.T, dir, script string) string {
	t.Helper()
	const fake = `curl() { for a in "$@"; do printf '[%s]' "$a"; done; case " $* " in *" @- "*) printf '<'; cat; printf '>';; esac; echo; }
`
	cmd := exec.CommandContext(t.Context(), "sh", "-c", fake+script) //nolint:gosec // the script is what is under test
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("sh: %v", err)
	}
	return string(out)
}

func onlyFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	got := names(t, dir)
	if len(got) != len(want) {
		t.Fatalf("files %q, want %q", got, want)
	}
}

func TestQuoting(t *testing.T) {
	const link = "https://notes.example/files/abc"
	l := Link{url: func() string { return link }}
	for _, name := range hostile {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("content"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			script string
			want   string
		}{
			{uploadCommand(link, name, 7, 100), "[" + link + "]<content>"},
			{uploadCommand(link, name, 7, 3), "bytes 6-6/7][--data-binary][@-][" + link + "]<t>"},
			{uploadCommand(link, name, -1, 100), "bytes 0-6/7][--data-binary][@-][" + link + "]<content>"},
			{DownloadCommand(l, name), "[--no-clobber][-o][./" + safeName(name) + "][" + link + "]"},
			{"printf '[%s]' " + quote(name), "[" + name + "]"},
		} {
			if out := run(t, dir, c.script); !strings.Contains(out, c.want) {
				t.Errorf("%q: %q lacks %q", name, out, c.want)
			}
		}
		onlyFiles(t, dir, name)
	}
}

func TestLoopSendsEveryByteOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("abcdefgh"), 0o600); err != nil {
		t.Fatal(err)
	}
	for part, want := range map[int64][]string{
		3: {"0-2/8", "<abc>", "3-5/8", "<def>", "6-7/8", "<gh>"},
		4: {"0-3/8", "<abcd>", "4-7/8", "<efgh>"},
	} {
		out := run(t, dir, uploadCommand("https://notes.example/x", "f", 8, part))
		if strings.Count(out, "\n") != len(want)/2 {
			t.Errorf("part %d: %s", part, out)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("part %d lacks %q: %s", part, w, out)
			}
		}
	}
}

// The loop stops at a refused part, and does not call nothing an upload.
func TestLoopFails(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"f": "abcdefgh", "empty": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, script := range map[string]string{
		"refused": "curl() { echo sent >>log; return 22; }\n" + uploadCommand("u", "f", 8, 3),
		"missing": "curl() { echo sent >>log; }\n" + uploadCommand("u", "absent", -1, 3),
		"empty":   "curl() { echo sent >>log; }\n" + uploadCommand("u", "empty", -1, 3),
	} {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", script) //nolint:gosec // the script is what is under test
		cmd.Dir = dir
		if err := cmd.Run(); err == nil {
			t.Errorf("%s: success", name)
		}
	}
	log, err := os.ReadFile(filepath.Join(dir, "log")) //nolint:gosec // a test directory
	if err != nil || string(log) != "sent\n" {
		t.Errorf("sent %q, %v", log, err)
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"report.pdf":                      "report.pdf",
		"../../etc/passwd":                "passwd",
		`C:\dir\name.txt`:                 "name.txt",
		"/":                               "download",
		"..":                              "download",
		"":                                "download",
		".hidden":                         "hidden",
		" . .x ":                          "x",
		"a\r\nb\x00c\x1b[1m":              "a  bc[1m",
		"evil\u202efdp.exe":               "evilfdp.exe",
		"Отчёт за 2025 год.pdf":           "Отчёт за 2025 год.pdf",
		"報告書.txt":                         "報告書.txt",
		strings.Repeat("ё", 300):          strings.Repeat("ё", 127),
		strings.Repeat("a", 300) + ".tar": strings.Repeat("a", 251) + ".tar",
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range append(hostile, "x/\x01/..", "a."+strings.Repeat("b", 300)) {
		got := safeName(in)
		if got == "" || len(got) > maxName || !utf8.ValidString(got) || strings.ContainsAny(got, `/\`) ||
			strings.HasPrefix(got, ".") || strings.IndexFunc(got, unicode.IsControl) >= 0 {
			t.Errorf("safeName(%q) = %q", in, got)
		}
	}
}

func TestDisposition(t *testing.T) {
	for in, want := range map[string]string{
		"a.txt":              `attachment; filename="a.txt"; filename*=UTF-8''a.txt`,
		`a"; x=y.txt`:        `attachment; filename="a_; x=y.txt"; filename*=UTF-8''a%22%3B%20x%3Dy.txt`,
		"a\r\nSet-Cookie: 1": `attachment; filename="a  Set-Cookie: 1"; filename*=UTF-8''a%20%20Set-Cookie%3A%201`,
		"../ё.pdf":           `attachment; filename="_.pdf"; filename*=UTF-8''%D1%91.pdf`,
		"100%.txt":           `attachment; filename="100%.txt"; filename*=UTF-8''100%25.txt`,
	} {
		if got := disposition(in); got != want {
			t.Errorf("disposition(%q) = %q, want %q", in, got, want)
		}
	}
}
