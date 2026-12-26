package nanos3

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxKeyBytes is the S3 limit of a key, KeyPrefix included.
const maxKeyBytes = 1024

// keyProblem says why key cannot name a new object, or returns "".
//
// S3 itself accepts almost any key. These rules keep out the keys that stores
// disagree on: a file-backed store reads "a//b" and "a/b" as one object, and a
// proxy may resolve "a/../b" to a key of another tenant.
func keyProblem(key string) string {
	if why := storedKeyProblem(key); why != "" {
		return why
	}
	if strings.Contains(key, `\`) {
		return "has a backslash, which some stores read as a slash"
	}
	if strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/") || strings.Contains(key, "//") {
		return "has an empty segment: a slash at the start or the end, or two in a row"
	}
	return ""
}

// storedKeyProblem says why key cannot name an object that already exists. It
// accepts the empty segments that keyProblem refuses, so an object that
// another tool stored, such as a folder marker "a/", can be deleted.
func storedKeyProblem(key string) string {
	switch {
	case key == "":
		return "is empty"
	case !utf8.ValidString(key):
		return "is not valid UTF-8"
	case strings.ContainsFunc(key, unprintable):
		return "holds a control character"
	}
	return dotSegmentProblem(key)
}

// unprintable reports whether XML cannot carry r. The SDK then writes another
// character, and a DeleteMany would delete the object of another key.
func unprintable(r rune) bool { return unicode.IsControl(r) || r == '\uFFFE' || r == '\uFFFF' }

func dotSegmentProblem(key string) string {
	for segment := range strings.SplitSeq(key, "/") {
		if segment == "." || segment == ".." {
			return `has a "." or ".." segment`
		}
	}
	return ""
}

// objectKey returns the key in the bucket for a caller's key.
func (b *Bucket) objectKey(op, key string, problem func(string) string) (string, error) {
	why := problem(key)
	full := b.prefix + key
	if why == "" && len(full) > maxKeyBytes {
		why = fmt.Sprintf("is %d bytes with the key prefix, the limit is %d", len(full), maxKeyBytes)
	}
	if why != "" {
		return "", invalid(op, key, "the key "+why)
	}
	return full, nil
}

// listPrefix returns the prefix in the bucket for a caller's prefix. The last
// segment may be partial, so "a/." is a prefix of "a/.hidden".
func (b *Bucket) listPrefix(op, prefix string) (string, error) {
	full := b.prefix + prefix
	why := ""
	switch {
	case !utf8.ValidString(prefix):
		why = "is not valid UTF-8"
	case strings.ContainsFunc(prefix, unprintable):
		why = "holds a control character"
	case strings.HasPrefix(prefix, "/"):
		why = "starts with a slash"
	case len(full) > maxKeyBytes:
		why = "is too long"
	default:
		if folders, _, found := strings.CutLast(prefix, "/"); found {
			why = dotSegmentProblem(folders)
		}
	}
	if why != "" {
		return "", invalid(op, prefix, "the prefix "+why)
	}
	return full, nil
}
