package transfer

import (
	"strconv"
	"strings"
)

// PartSize is the most one request of UploadCommand sends, under the limit of
// about 100 MB that some front doors set on a request.
const PartSize = 64 << 20

// quote makes s one word of sh, whatever is in it. NUL cannot be passed to a
// program and is dropped.
func quote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "\x00", ""), "'", `'\''`) + "'"
}

// DownloadCommand is the curl line that fetches link into the current
// directory. name may come from anywhere: it is made a plain file name, and
// curl does not overwrite a file that is there.
func DownloadCommand(link Link, name string) string {
	return "curl -sSg --fail --no-clobber -o " + quote("./"+safeName(name)) + " " + quote(link.URL())
}

// ResumeCommand is the curl line that goes on with a download that broke off:
// it asks for what the file of DownloadCommand lacks, and fetches the whole
// file if there is none. It works while the link lives: until its end, and
// until the file went through once.
//
// It goes on with whatever file has that name. DownloadCommand saves under
// another name (name.1) if the name was taken: then this line is not for that
// download.
//
// On a link that is used up or ended, curl fails with 404 and leaves the file
// as it is, so a complete file also gets that error. curl takes a 416 answer
// to a resume for "already complete" and succeeds without writing: so it does
// if the file is complete and the server has not noticed, but also if the file
// is longer than what the link has sent, which then is some other file. Where
// it matters, check the size or the hash.
func ResumeCommand(link Link, name string) string {
	return "curl -sSg --fail -C - -o " + quote("./"+safeName(name)) + " " + quote(link.URL())
}

// UploadCommand is the sh command that sends the local file at path to link.
// size is the file's length, or -1 if not known. A file of at most PartSize
// takes one curl line; else it is a loop that sends parts, in a subshell.
func UploadCommand(link Link, path string, size int64) string {
	return uploadCommand(link.URL(), path, size, PartSize)
}

func uploadCommand(url, path string, size, part int64) string {
	const curl = "curl -sSg --fail-with-body -X PUT -H 'Content-Type: application/octet-stream'"
	// The path only ever names the file of a redirection: curl never reads
	// it, so nothing in it can be taken for an option or a pattern.
	if size >= 0 && size <= part {
		return curl + " --data-binary @- " + quote(url) + " < " + quote(path)
	}
	return strings.Join([]string{
		"(",
		"f=" + quote(path),
		`[ -r "$f" ] || { echo 'cannot read the file' >&2; exit 1; }`,
		`n=$(($(wc -c < "$f")))`,
		`[ "$n" -gt 0 ] || { echo 'the file is empty' >&2; exit 1; }`,
		"p=" + strconv.FormatInt(part, 10),
		"o=0",
		`while [ "$o" -lt "$n" ]; do`,
		`  e=$((o + p - 1)); [ "$e" -lt "$n" ] || e=$((n - 1))`,
		`  tail -c +$((o + 1)) < "$f" | head -c $((e - o + 1)) |`,
		"    " + curl + ` -H "Content-Range: bytes $o-$e/$n" --data-binary @- ` + quote(url) + " || exit 1",
		"  o=$((e + 1))",
		"done",
		")",
	}, "\n")
}
