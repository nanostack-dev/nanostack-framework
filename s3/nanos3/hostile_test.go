package nanos3_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

// silencer is a proxy that can drop its open connections without closing them,
// as a NAT that forgets them does.
type silencer struct {
	net.Listener

	target string
	mu     sync.Mutex
	silent []*atomic.Bool
	dials  atomic.Int32
}

func newSilencer(t *testing.T, target string) *silencer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &silencer{Listener: l, target: target}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			client, acceptErr := l.Accept()
			if acceptErr != nil {
				return
			}
			s.dials.Add(1)
			silent := &atomic.Bool{}
			s.mu.Lock()
			s.silent = append(s.silent, silent)
			s.mu.Unlock()
			server, dialErr := net.Dial("tcp", target)
			if dialErr != nil {
				_ = client.Close()
				continue
			}
			t.Cleanup(func() { _, _ = client.Close(), server.Close() })
			go pump(server, client, silent)
			go pump(client, server, silent)
		}
	}()
	return s
}

func pump(to io.Writer, from io.Reader, silent *atomic.Bool) {
	buf := make([]byte, 32<<10)
	for {
		n, err := from.Read(buf)
		if err != nil {
			return
		}
		if !silent.Load() {
			_, _ = to.Write(buf[:n])
		}
	}
}

func (s *silencer) silence() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.silent {
		conn.Store(true)
	}
}

// HTTP/2 keeps one connection for every request, so without a ping the retries
// of a request all use the connection that is dead.
func TestADeadHTTP2ConnectionIsReplaced(t *testing.T) {
	var protocol atomic.Value
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protocol.Store(r.Proto)
		w.Header().Set("Etag", `"e"`)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, emptyList)
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.CloseClientConnections)
	proxy := newSilencer(t, server.Listener.Addr().String())
	cfg := settings("https://" + proxy.Addr().String())
	cfg.RequestTimeout = time.Second
	b, err := nanos3.NewTrusting(t.Context(), cfg, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	if protocol.Load() != "HTTP/2.0" {
		t.Fatalf("the test speaks %v", protocol.Load())
	}
	proxy.silence()
	if _, err = b.Head(t.Context(), "a"); err != nil || proxy.dials.Load() != 2 {
		t.Fatalf("Head = %v after %d connections, want a second connection", err, proxy.dials.Load())
	}
}

// A server that answers 200 to everything would lose every object.
func TestAServerThatIsNotS3FailsTheStart(t *testing.T) {
	for _, answer := range []string{"", "ok", `{"ok":true}`, "<Foo/>", "<html></html>",
		"<ListBucketResult><Name>other</Name></ListBucketResult>"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, answer)
		}))
		cfg := settings(server.URL)
		cfg.Required = false
		if _, err := nanos3.NewBucket(
			t.Context(),
			cfg,
			slog.New(slog.DiscardHandler),
			nil,
		); !errors.Is(
			err,
			nanos3.ErrRejected,
		) {
			t.Errorf("a server that answers %q: NewBucket = %v, want ErrRejected", answer, err)
		}
		server.Close()
	}
	f := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.Header().Del("Etag") })
	b := f.open(t, nil)
	for _, size := range []int64{1, 9 << 20} {
		_, err := b.Put(t.Context(), "a", bytes.NewReader(make([]byte, size)), nanos3.PutOptions{Size: size})
		if !errors.Is(err, nanos3.ErrRejected) {
			t.Errorf("Put of %d bytes without a real answer = %v, want ErrRejected", size, err)
		}
	}
}

type dripReader struct{ reads atomic.Int32 }

func (r *dripReader) Read(p []byte) (int, error) {
	r.reads.Add(1)
	time.Sleep(5 * time.Millisecond)
	p[0] = 'x'
	return 1, nil
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, nil }

func TestPutStopsReadingASlowBody(t *testing.T) {
	b := newFake(t, nil).open(t, nil)
	for name, slow := range map[string]io.Reader{"slow": &dripReader{}, "empty reads": emptyReader{}} {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		start := time.Now()
		_, err := b.Put(ctx, "a", slow, nanos3.PutOptions{Size: nanos3.UnknownSize})
		if took := time.Since(
			start,
		); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, io.ErrNoProgress) ||
			took > 2*time.Second {
			t.Errorf("%s: Put = %v after %v, want the end of the context", name, err, took)
		}
		cancel()
	}
	// A part that the store refuses also ends the reading.
	f := newFake(t, multipart(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut {
			fail(w, http.StatusForbidden, "AccessDenied")
			return true
		}
		return false
	}))
	drip := &dripReader{}
	source := io.MultiReader(bytes.NewReader(make([]byte, 9<<20)), drip)
	_, err := f.open(t, nil).Put(t.Context(), "big", source, nanos3.PutOptions{Size: nanos3.UnknownSize})
	if reads := drip.reads.Load(); !errors.Is(err, nanos3.ErrAccessDenied) || reads > 200 {
		t.Errorf("Put = %v after %d slow reads, want the refusal at once", err, reads)
	}
}

func TestTheErrorOfAReaderStaysOutOfTheSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
	b, err := nanos3.NewBucket(t.Context(), settings(newFake(t, nil).URL), slog.New(slog.DiscardHandler), tp)
	if err != nil {
		t.Fatal(err)
	}
	ctx, parent := tp.Tracer("test").Start(t.Context(), "parent")
	_, err = b.Put(ctx, "a", errorReader{errors.New("tenant-42/secret.pdf broke")}, nanos3.PutOptions{Size: 1})
	parent.End()
	if err == nil || !strings.Contains(err.Error(), "tenant-42") {
		t.Fatalf("Put = %v, want the reader's error", err)
	}
	if text := recorder.Ended()[0].Status().Description; text != "the body could not be read" {
		t.Fatalf("the span says %q", text)
	}
}

func TestAFolderMarkerOfThePrefixIsNotAnObject(t *testing.T) {
	f := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<ListBucketResult><Name>files</Name><Contents><Key>env/</Key></Contents>`+
			`<Contents><Key>env/dir/</Key></Contents><Contents><Key>env/a</Key></Contents></ListBucketResult>`)
	})
	page, err := f.open(t, func(c *nanos3.Config) { c.KeyPrefix = "env" }).List(t.Context(), "", nanos3.ListOptions{})
	if err != nil || len(page.Objects) != 2 || page.Objects[0].Key != "dir/" || page.Objects[1].Key != "a" {
		t.Fatalf("List = %+v, %v, want dir/ and a", page.Objects, err)
	}
}

func TestDeleteManyStopsAtARequestThatFails(t *testing.T) {
	f := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) { fail(w, 503, "SlowDown") })
	keys := make([]string, 3500)
	for i := range keys {
		keys[i] = fmt.Sprintf("k%04d", i)
	}
	err := f.open(t, func(c *nanos3.Config) { c.MaxAttempts = 2 }).DeleteMany(t.Context(), keys)
	failure, ok := errors.AsType[*nanos3.DeleteError](err)
	if !ok || len(failure.Failed) != 3500 || len(f.seen()) != 2 {
		t.Fatalf("DeleteMany = %v after %d requests, want every key failed after 2 attempts", err, len(f.seen()))
	}
}

func TestCheckUploadRefusesANegativeLimit(t *testing.T) {
	_, err := newFake(t, nil).open(t, nil).CheckUpload(t.Context(), "a", nanos3.UploadLimits{MaxSize: -1})
	if !errors.Is(err, nanos3.ErrInvalidArgument) {
		t.Fatalf("CheckUpload = %v, want ErrInvalidArgument: it would check nothing", err)
	}
	_, err = newFake(t, nil).open(t, nil).Put(t.Context(), "a", nil, nanos3.PutOptions{IfMatch: "a\nb"})
	if !errors.Is(err, nanos3.ErrInvalidArgument) {
		t.Fatalf("Put with a broken ETag = %v, want ErrInvalidArgument", err)
	}
}
