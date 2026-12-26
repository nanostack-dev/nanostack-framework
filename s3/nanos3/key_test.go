package nanos3_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

func TestAKeyThatStoresReadDifferentlyIsRefused(t *testing.T) {
	f := newFake(t, nil)
	b := f.open(t, func(c *nanos3.Config) { c.KeyPrefix = "env" })
	for name, key := range map[string]string{
		"empty": "", "leading slash": "/a", "trailing slash": "a/", "two slashes": "a//b",
		"parent": "a/../b", "only parent": "..", "current": "./a", "last parent": "a/..",
		"new line": "a\nb", "nul": "a\x00b", "backslash": `a\b`, "not in XML": "a\uffff", "not UTF-8": "a\xff", "too long": strings.Repeat("k", 1021),
	} {
		if _, err := b.Put(t.Context(), key, nil, nanos3.PutOptions{}); !errors.Is(err, nanos3.ErrInvalidArgument) {
			t.Errorf("%s: Put = %v, want ErrInvalidArgument", name, err)
		}
	}
	for _, prefix := range []string{"/a", "../", "a/../b", "a/./", "a\x00"} {
		if _, err := b.List(t.Context(), prefix, nanos3.ListOptions{}); !errors.Is(err, nanos3.ErrInvalidArgument) {
			t.Errorf("List(%q) = %v, want ErrInvalidArgument", prefix, err)
		}
	}
	for _, key := range []string{"", "..", "a/../b", "a\ufffe"} {
		if err := b.DeleteMany(t.Context(), []string{"ok", key}); !errors.Is(err, nanos3.ErrInvalidArgument) {
			t.Errorf("DeleteMany(%q) = %v, want ErrInvalidArgument", key, err)
		}
	}
	if seen := f.seen(); len(seen) != 0 {
		t.Fatalf("a refused key was sent: %v", seen)
	}
}
