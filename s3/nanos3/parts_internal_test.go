package nanos3

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestPartReader(t *testing.T) {
	for name, tt := range map[string]struct {
		body string
		size int64
		want string // The parts, joined with "|".
		err  error
	}{
		"empty":                       {"", 0, "", nil},
		"empty, unknown":              {"", UnknownSize, "", nil},
		"smaller than a part":         {"abc", 3, "abc", nil},
		"exactly a part":              {"abcd", 4, "abcd", nil},
		"exactly a part, unknown":     {"abcd", UnknownSize, "abcd", nil},
		"one byte more":               {"abcde", 5, "abcd|e", nil},
		"one byte more, unknown":      {"abcde", UnknownSize, "abcd|e", nil},
		"two parts":                   {"abcdefgh", 8, "abcd|efgh", nil},
		"body too short":              {"abc", 4, "", ErrSizeMismatch},
		"body empty":                  {"", 4, "", ErrSizeMismatch},
		"body too long":               {"abcd", 3, "", ErrSizeMismatch},
		"body too long after a part":  {"abcde", 4, "", ErrSizeMismatch},
		"body short in a second part": {"abcdef", 8, "abcd", ErrSizeMismatch},
		"declared empty":              {"a", 0, "", ErrSizeMismatch},
	} {
		for kind, wrap := range map[string]func(io.Reader) io.Reader{
			"plain": func(r io.Reader) io.Reader { return r }, "one byte": iotest.OneByteReader,
			"data with EOF": iotest.DataErrReader,
		} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				r := &partReader{src: wrap(strings.NewReader(tt.body)), size: tt.size, partSize: 4}
				var parts []string
				var err error
				for last := false; !last && err == nil; {
					var part []byte
					if part, last, err = r.next(t.Context(), nil); err == nil {
						parts = append(parts, string(part))
					}
				}
				if got := strings.Join(parts, "|"); got != tt.want || !errors.Is(err, tt.err) {
					t.Fatalf("parts = %q, %v, want %q, %v", got, err, tt.want, tt.err)
				}
				if err == nil && r.total != int64(len(tt.body)) {
					t.Fatalf("total = %d, want %d", r.total, len(tt.body))
				}
			})
		}
	}
}

func TestPartReaderReusesItsBuffer(t *testing.T) {
	const part = 1 << 16
	r := &partReader{src: bytes.NewReader(make([]byte, 5*part)), size: 5 * part, partSize: part}
	first, _, err := r.next(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		next, _, nextErr := r.next(t.Context(), first)
		if nextErr != nil {
			t.Fatal(nextErr)
		}
		if &next[0] != &first[0] {
			t.Fatal("next allocated a new buffer, so an upload would hold more than its parts")
		}
	}
	if limit := part + part/4; cap(first) > limit {
		t.Fatalf("the buffer of a %d byte part holds %d", part, cap(first))
	}
}

func TestPartSizeFitsTheLargestObject(t *testing.T) {
	b := &Bucket{cfg: DefaultConfig()}
	for _, size := range []int64{UnknownSize, 0, 1, defaultPartSize * maxParts, defaultPartSize*maxParts + 1, maxObject} {
		got := b.partSize(size)
		if got < defaultPartSize || got*maxParts < size || got%mib != 0 {
			t.Errorf("partSize(%d) = %d: too small for %d parts", size, got, maxParts)
		}
	}
	if got := b.partSize(64 * mib); got != defaultPartSize {
		t.Errorf("partSize(64 MiB) = %d, want the configured %d", got, defaultPartSize)
	}
}

func TestEscapeKey(t *testing.T) {
	if got, want := escapeKey("a b/c+d%20/é?#&"), "a%20b/c%2Bd%2520/%C3%A9%3F%23%26"; got != want {
		t.Fatalf("escapeKey = %q, want %q", got, want)
	}
}
