package nanos3_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

func TestEachAnswerHasItsKind(t *testing.T) {
	for _, tt := range []struct {
		status int
		code   string
		want   error
	}{
		{404, "NoSuchKey", nanos3.ErrNotFound},
		{404, "NoSuchBucket", nanos3.ErrBucketNotFound},
		{412, "PreconditionFailed", nanos3.ErrPreconditionFailed},
		{403, "AccessDenied", nanos3.ErrAccessDenied},
		{403, "SignatureDoesNotMatch", nanos3.ErrAccessDenied},
		{401, "Unauthorized", nanos3.ErrAccessDenied},
		{416, "InvalidRange", nanos3.ErrInvalidRange},
		{409, "ConditionalRequestConflict", nanos3.ErrUnavailable},
		{429, "TooManyRequests", nanos3.ErrUnavailable},
		{500, "InternalError", nanos3.ErrUnavailable},
		{503, "SlowDown", nanos3.ErrUnavailable},
		{507, "InsufficientStorage", nanos3.ErrFull},
		{403, "QuotaExceeded", nanos3.ErrFull},
		{501, "NotImplemented", nanos3.ErrRejected},
		{520, "WebServerError", nanos3.ErrUnavailable},
		{400, "MalformedThing", nanos3.ErrRejected},
		{301, "PermanentRedirect", nanos3.ErrRejected},
	} {
		t.Run(tt.code, func(t *testing.T) {
			f := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Amz-Request-Id", "req-1")
				fail(w, tt.status, tt.code)
			})
			b := f.open(t, func(c *nanos3.Config) { c.MaxAttempts = 1 })
			_, err := b.Get(t.Context(), "org/file")
			failure, ok := errors.AsType[*nanos3.Error](err)
			if !ok || !errors.Is(err, tt.want) {
				t.Fatalf("Get = %v, want %v", err, tt.want)
			}
			if failure.Status != tt.status || failure.Code != tt.code || failure.RequestID != "req-1" ||
				failure.Key != "org/file" || failure.Op != "get" {
				t.Fatalf("failure = %+v", failure)
			}
		})
	}
}

func TestAnUnavailableStoreIsRetriedUpToTheLimit(t *testing.T) {
	f := newFake(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if content, _ := io.ReadAll(r.Body); string(content) != "hello" {
			t.Errorf("attempt %d sent %q", n, content)
		}
		if n < 3 {
			fail(w, http.StatusServiceUnavailable, "SlowDown")
		}
	})
	b := f.open(t, nil)
	if _, err := b.Put(t.Context(), "a", body("hello"), nanos3.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	if got := len(f.seen()); got != 3 {
		t.Fatalf("sent %d requests, want 3", got)
	}
	down := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		fail(w, http.StatusServiceUnavailable, "SlowDown")
	})
	b = down.open(t, func(c *nanos3.Config) { c.MaxAttempts = 2 })
	if err := b.Delete(t.Context(), "a"); !errors.Is(err, nanos3.ErrUnavailable) {
		t.Fatalf("Delete = %v, want ErrUnavailable", err)
	}
	if got := len(down.seen()); got != 2 {
		t.Fatalf("sent %d requests, want MaxAttempts", got)
	}
}

// A second attempt would find the object of the first one, whose answer was
// lost, and report that somebody else holds the key.
func TestAConditionalPutIsNotRetried(t *testing.T) {
	for name, opts := range map[string]nanos3.PutOptions{
		"absent": {Size: 1, IfAbsent: true}, "match": {Size: 1, IfMatch: `"e"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, func(n int, w http.ResponseWriter, _ *http.Request) {
				if n == 1 {
					fail(w, http.StatusInternalServerError, "InternalError")
					return
				}
				fail(w, http.StatusPreconditionFailed, "PreconditionFailed")
			})
			_, err := f.open(t, nil).Put(t.Context(), "a", body("x"), opts)
			if !errors.Is(err, nanos3.ErrUnavailable) || len(f.seen()) != 1 {
				t.Fatalf("Put = %v after %d requests, want ErrUnavailable after 1", err, len(f.seen()))
			}
		})
	}
}

func TestAStoreThatHangsTimesOutAndIsRetried(t *testing.T) {
	release := make(chan struct{})
	f := newFake(t, func(n int, _ http.ResponseWriter, r *http.Request) {
		if n == 1 {
			_, _ = io.Copy(io.Discard, r.Body)
			<-release
		}
	})
	t.Cleanup(func() { close(release) })
	b := f.open(t, func(c *nanos3.Config) { c.RequestTimeout = 200 * time.Millisecond })
	start := time.Now()
	if _, err := b.Put(t.Context(), "a", body("x"), nanos3.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	if n, took := len(f.seen()), time.Since(start); n != 2 || took < 200*time.Millisecond || took > 5*time.Second {
		t.Fatalf("%d requests in %v, want a second one after the timeout", n, took)
	}
}

func TestADownloadThatStallsFails(t *testing.T) {
	release := make(chan struct{})
	f := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "12345")
		_ = http.NewResponseController(w).Flush()
		<-release
	})
	t.Cleanup(func() { close(release) })
	r, err := f.open(t, func(c *nanos3.Config) { c.RequestTimeout = 200 * time.Millisecond }).Get(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	time.Sleep(400 * time.Millisecond) // A slow caller is not a stalled store.
	got, err := io.ReadAll(r)
	if string(got) != "12345" || !errors.Is(err, nanos3.ErrUnavailable) {
		t.Fatalf("read %q, %v, want the first bytes and ErrUnavailable", got, err)
	}
}

func TestATruncatedDownloadIsAnError(t *testing.T) {
	f := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "12345")
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	})
	r, err := f.open(t, nil).Get(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err = io.ReadAll(r); !errors.Is(err, nanos3.ErrUnavailable) {
		t.Fatalf("ReadAll = %v, want ErrUnavailable", err)
	}
}

func TestARangeThatTheStoreIgnoresIsAnError(t *testing.T) {
	f := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "whole object") })
	if _, err := f.open(t, nil).
		GetRange(t.Context(), "a", nanos3.Range{Offset: 6}); !errors.Is(
		err,
		nanos3.ErrRejected,
	) {
		t.Fatalf("GetRange = %v, want ErrRejected: the caller would read the wrong bytes", err)
	}
}

func TestTheCallersContextIsInTheError(t *testing.T) {
	release := make(chan struct{})
	f := newFake(t, func(int, http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	b := f.open(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := b.Head(ctx, "a"); !errors.Is(err, context.Canceled) || errors.Is(err, nanos3.ErrUnavailable) {
		t.Fatalf("Head = %v, want only context.Canceled", err)
	}
	ctx, cancel = context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := b.Head(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, nanos3.ErrUnavailable) {
		t.Fatalf("Head = %v, want context.DeadlineExceeded and ErrUnavailable", err)
	}
}

// Stores differ on the new checksum headers, so no request may have one.
func TestNoRequestHasAnOptionalChecksum(t *testing.T) {
	f := newFake(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `<DeleteResult></DeleteResult>`)
		}
	})
	b := f.open(t, nil)
	if _, err := b.Put(t.Context(), "a", body("x"), nanos3.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := b.DeleteMany(t.Context(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	for i, h := range f.headers {
		for name := range h {
			lower := strings.ToLower(name)
			if strings.Contains(lower, "checksum") || strings.Contains(lower, "trailer") ||
				lower == "content-encoding" {
				t.Errorf("%s has header %s", f.requests[i], name)
			}
		}
		if hash := h.Get("X-Amz-Content-Sha256"); len(hash) != 64 {
			t.Errorf("%s does not sign its body: %q", f.requests[i], hash)
		}
	}
	if f.headers[1].Get("Content-Md5") == "" {
		t.Error("DeleteObjects has no Content-MD5")
	}
}

func TestDeleteManyReportsEachKeyThatFails(t *testing.T) {
	f := newFake(t, func(n int, w http.ResponseWriter, _ *http.Request) {
		if n == 1 {
			_, _ = io.WriteString(w, `<DeleteResult><Error><Key>env/k0003</Key><Code>AccessDenied</Code></Error>`+
				`<Error><Key>env/k0004</Key><Code>NoSuchKey</Code></Error></DeleteResult>`)
			return
		}
		fail(w, http.StatusForbidden, "AccessDenied")
	})
	b := f.open(t, func(c *nanos3.Config) { c.KeyPrefix = "env" })
	keys := make([]string, 1002)
	for i := range keys {
		keys[i] = "k" + string([]byte{byte('0' + i/1000), byte('0' + i/100%10), byte('0' + i/10%10), byte('0' + i%10)})
	}
	failure, ok := errors.AsType[*nanos3.DeleteError](b.DeleteMany(t.Context(), keys))
	if !ok || len(failure.Failed) != 3 || !errors.Is(failure, nanos3.ErrAccessDenied) {
		t.Fatalf("DeleteMany = %v, want three keys with ErrAccessDenied", failure)
	}
	for i, want := range []string{"k0003", "k1000", "k1001"} {
		if failure.Failed[i].Key != want {
			t.Errorf("failed key %d = %q, want %q", i, failure.Failed[i].Key, want)
		}
	}
}

func closedAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return "http://" + l.Addr().String()
}

func TestStart(t *testing.T) {
	answer := func(h http.HandlerFunc) string {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return s.URL
	}
	for name, tt := range map[string]struct {
		endpoint string
		optional bool
		want     error
		hint     string
	}{
		"refused key": {endpoint: answer(func(w http.ResponseWriter, _ *http.Request) { fail(w, 403, "InvalidAccessKeyId") }),
			optional: true, want: nanos3.ErrAccessDenied, hint: "check access_key_id"},
		"no bucket": {endpoint: answer(func(w http.ResponseWriter, _ *http.Request) { fail(w, 404, "NoSuchBucket") }),
			optional: true, want: nanos3.ErrBucketNotFound, hint: `bucket "files" must exist`},
		"a web site": {endpoint: answer(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<!doctype html><p>hi") }),
			optional: true, want: nanos3.ErrRejected, hint: "check endpoint"},
		"down":           {endpoint: closedAddress(t), want: nanos3.ErrUnavailable, hint: "right and reachable"},
		"down, optional": {endpoint: closedAddress(t), optional: true},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := settings(tt.endpoint)
			cfg.Required = !tt.optional
			cfg.MaxAttempts = 1
			b, err := nanos3.NewBucket(t.Context(), cfg, slog.New(slog.DiscardHandler), nil)
			if tt.want == nil {
				if err != nil || b.CheckHealth(t.Context()) != nil {
					t.Fatalf("NewBucket = %v, want a start without the store", err)
				}
				return
			}
			if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.hint) {
				t.Fatalf("NewBucket = %v, want %v with %q", err, tt.want, tt.hint)
			}
		})
	}
}

func TestHealthFollowsTheStoreWithoutARequestPerProbe(t *testing.T) {
	f := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) { fail(w, 503, "SlowDown") })
	b := f.open(t, func(c *nanos3.Config) { c.MaxAttempts = 1 })
	for range 5 {
		if err := b.CheckHealth(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("%d requests for 5 probes right after the start check", n)
	}
	nanos3.ExpireHealth(b)
	if err := b.CheckHealth(t.Context()); !errors.Is(err, nanos3.ErrUnavailable) {
		t.Fatalf("CheckHealth = %v, want ErrUnavailable", err)
	}
	first := b.CheckHealth(t.Context()).Error()
	if second := b.CheckHealth(t.Context()).Error(); first != second {
		t.Fatalf("the text of the same failure changes, so each probe logs a line:\n%s\n%s", first, second)
	}
}
