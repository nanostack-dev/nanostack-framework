package nanos3_test

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

// fakeStore answers as a test says, for failures that a real store does not
// give on demand. The contract suite covers the ordinary answers.
type fakeStore struct {
	*httptest.Server

	mu       sync.Mutex
	requests []string // "METHOD path?query" of each request after the start check.
	headers  []http.Header
}

const emptyList = `<?xml version="1.0"?><ListBucketResult><Name>files</Name><IsTruncated>false</IsTruncated></ListBucketResult>`

// newFake starts a store that passes the start check, and then calls handle
// with the number of the request, from 1.
func newFake(t *testing.T, handle func(n int, w http.ResponseWriter, r *http.Request)) *fakeStore {
	t.Helper()
	f := &fakeStore{}
	started := false
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		first := !started
		started = true
		if !first {
			f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
			f.headers = append(f.headers, r.Header.Clone())
		}
		n := len(f.requests)
		f.mu.Unlock()
		if first {
			_, _ = io.WriteString(w, emptyList)
			return
		}
		w.Header().Set("Etag", `"e"`) // Every S3 answer to a Put has one.
		handle(n, w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeStore) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func (f *fakeStore) open(t *testing.T, change func(*nanos3.Config)) *nanos3.Bucket {
	t.Helper()
	cfg := settings(f.URL)
	if change != nil {
		change(&cfg)
	}
	b, err := nanos3.NewBucket(t.Context(), cfg, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func fail(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code><Message>because</Message></Error>`, code)
}

func body(s string) io.Reader { return strings.NewReader(s) }
