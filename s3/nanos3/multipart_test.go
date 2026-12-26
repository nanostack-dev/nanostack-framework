package nanos3_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

// multipart answers the requests of a multipart upload, except those that
// fails returns true for.
func multipart(fails func(http.ResponseWriter, *http.Request) bool) func(int, http.ResponseWriter, *http.Request) {
	return func(_ int, w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if fails(w, r) {
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Query().Has("uploads"):
			_, _ = io.WriteString(
				w,
				`<InitiateMultipartUploadResult><UploadId>up-1</UploadId></InitiateMultipartUploadResult>`,
			)
		case r.Method == http.MethodPut:
			w.Header().Set("Etag", `"part"`)
		case r.Method == http.MethodPost:
			_, _ = io.WriteString(
				w,
				`<CompleteMultipartUploadResult><ETag>"all"</ETag></CompleteMultipartUploadResult>`,
			)
		}
	}
}

func aborts(requests []string) (n int) {
	for _, r := range requests {
		if strings.HasPrefix(r, "DELETE /files/big?") && strings.Contains(r, "uploadId=up-1") {
			n++
		}
	}
	return n
}

type panicReader struct{ after io.Reader }

func (r panicReader) Read(p []byte) (int, error) {
	n, err := r.after.Read(p)
	if err != nil {
		panic("reader")
	}
	return n, nil
}

func TestAFailedMultipartUploadIsAborted(t *testing.T) {
	const size = 20 << 20
	broken := errors.New("disk")
	zeros := func(n int) io.Reader { return bytes.NewReader(make([]byte, n)) }
	for name, tt := range map[string]struct {
		fails func(http.ResponseWriter, *http.Request) bool
		body  func(context.CancelFunc) io.Reader
		opts  nanos3.PutOptions
		want  error
	}{
		"part refused": {
			fails: func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Query().Get("partNumber") == "2" {
					fail(w, http.StatusForbidden, "AccessDenied")
					return true
				}
				return false
			},
			want: nanos3.ErrAccessDenied,
		},
		"completion lost": {
			fails: func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPost && r.URL.Query().Has("uploadId") {
					fail(w, http.StatusNotFound, "NoSuchUpload")
					return true
				}
				return false
			},
			want: nanos3.ErrUnavailable,
		},
		"completion refused in a 200": {
			fails: func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPost && r.URL.Query().Has("uploadId") {
					fail(w, http.StatusOK, "AccessDenied")
					return true
				}
				return false
			},
			want: nanos3.ErrAccessDenied,
		},
		"body fails": {body: func(context.CancelFunc) io.Reader {
			return io.MultiReader(zeros(size/2), errorReader{broken})
		}, want: broken},
		"body short": {body: func(context.CancelFunc) io.Reader { return zeros(size - 1) }, want: nanos3.ErrSizeMismatch},
		"body long":  {body: func(context.CancelFunc) io.Reader { return zeros(size + 1) }, want: nanos3.ErrSizeMismatch},
		"cancelled": {body: func(cancel context.CancelFunc) io.Reader {
			return io.MultiReader(zeros(size/2), callReader{cancel}, zeros(size/2))
		}, want: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			if tt.fails == nil {
				tt.fails = func(http.ResponseWriter, *http.Request) bool { return false }
			}
			f := newFake(t, multipart(tt.fails))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			content := zeros(size)
			if tt.body != nil {
				content = tt.body(cancel)
			}
			_, err := f.open(t, nil).Put(ctx, "big", content, nanos3.PutOptions{Size: size})
			if !errors.Is(err, tt.want) || errors.Is(err, nanos3.ErrNotFound) {
				t.Fatalf("Put = %v, want %v", err, tt.want)
			}
			if got := aborts(f.seen()); got != 1 {
				t.Fatalf("sent %d aborts, want 1: %v", got, f.seen())
			}
		})
	}
	t.Run("reader panics", func(t *testing.T) {
		f := newFake(t, multipart(func(http.ResponseWriter, *http.Request) bool { return false }))
		b := f.open(t, nil)
		defer func() {
			if recover() == nil || aborts(f.seen()) != 1 {
				t.Errorf("want the panic and an abort: %v", f.seen())
			}
		}()
		_, _ = b.Put(t.Context(), "big", panicReader{zeros(size / 2)}, nanos3.PutOptions{Size: nanos3.UnknownSize})
	})
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

type callReader struct{ call func() }

func (r callReader) Read([]byte) (int, error) { r.call(); return 0, io.EOF }

func TestAnUploadSendsAtMostItsConcurrency(t *testing.T) {
	var now, most atomic.Int32
	f := newFake(t, multipart(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut {
			n := now.Add(1)
			defer now.Add(-1)
			for old := most.Load(); n > old; old = most.Load() {
				if most.CompareAndSwap(old, n) {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
		}
		return false
	}))
	b := f.open(t, func(c *nanos3.Config) { c.PartSize, c.UploadConcurrency = 5<<20, 2 })
	got, err := b.Put(t.Context(), "big", bytes.NewReader(make([]byte, 32<<20)), nanos3.PutOptions{Size: 32 << 20})
	if err != nil || got.ETag != `"all"` || got.Size != 32<<20 {
		t.Fatalf("Put = %+v, %v", got, err)
	}
	if most.Load() != 2 {
		t.Fatalf("%d parts at a time, want 2", most.Load())
	}
}
