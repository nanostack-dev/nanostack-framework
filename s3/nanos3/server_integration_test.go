//go:build integration

package nanos3_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"testing"
	"time"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
	"github.com/nanostack-dev/nanostack-framework/s3/s3test"
)

func discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestAStoreThatStops(t *testing.T) {
	server := s3test.StartServer(t)
	cfg := server.Config()
	cfg.MaxAttempts, cfg.RequestTimeout = 2, 500*time.Millisecond
	b := s3test.Open(t, cfg)
	put(t, b, "a", "1")

	server.Pause(t)
	_, err := b.Head(t.Context(), "a")
	wantErr(t, "Head of a store that hangs", err, nanos3.ErrUnavailable)
	server.Resume(t)
	if got := read(t, b, "a"); got != "1" {
		t.Errorf("after the pause the object holds %q", got)
	}

	server.Stop(t)
	_, err = b.Put(t.Context(), "b", body("1"), nanos3.PutOptions{Size: 1})
	wantErr(t, "Put to a store that is down", err, nanos3.ErrUnavailable)
	nanos3.ExpireHealth(b)
	wantErr(t, "CheckHealth of a store that is down", b.CheckHealth(t.Context()), nanos3.ErrUnavailable)
}

// A browser asks the store before it sends an upload from another origin.
func TestTheLocalStoreAcceptsABrowser(t *testing.T) {
	signed, err := s3test.Open(t, s3test.StartServer(t).Config()).PresignUpload(t.Context(), "a", nanos3.UploadOptions{
		Lifetime: time.Minute, ContentType: "image/png", Size: 1, IfAbsent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions, signed.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set("Access-Control-Request-Method", "PUT")
	req.Header.Set("Access-Control-Request-Headers", "content-type,if-none-match")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("the preflight = %d %v", resp.StatusCode, resp.Header)
	}
}

// TestMemoryStaysBounded uploads 200 MB of an unknown size and checks that the
// heap holds only the parts in progress.
func TestMemoryStaysBounded(t *testing.T) {
	b := s3test.Bucket(t)
	const size = 200 << 20
	var peak uint64
	source := &sampled{Reader: io.LimitReader(zeroReader{}, size), peak: &peak}
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if _, err := b.Put(ctx, "big", source, nanos3.PutOptions{Size: nanos3.UnknownSize}); err != nil {
		t.Fatal(err)
	}
	// Three parts of 8 MiB, twice for a buffer that grows, and the collector's slack.
	if used := peak - min(peak, before.HeapAlloc); used > 100<<20 {
		t.Fatalf("the heap grew by %d MiB for a 200 MiB upload", used>>20)
	}
	if _, err := b.Head(ctx, "big"); err != nil {
		t.Fatal(err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type sampled struct {
	io.Reader

	peak  *uint64
	count int
}

func (s *sampled) Read(p []byte) (int, error) {
	if s.count++; s.count%50 == 0 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		*s.peak = max(*s.peak, m.HeapAlloc)
	}
	return s.Reader.Read(p)
}

// A cancelled upload leaves no parts that the provider bills.
func TestACancelledUploadLeavesNoParts(t *testing.T) {
	cfg := s3test.StartServer(t).Config()
	b := s3test.Open(t, cfg)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	content := io.MultiReader(bytes.NewReader(make([]byte, 20<<20)), callReader{cancel}, zeroReader{})
	if _, err := b.Put(
		ctx,
		"big",
		content,
		nanos3.PutOptions{Size: nanos3.UnknownSize},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("Put = %v, want context.Canceled", err)
	}
	if uploads := nanos3.OpenUploads(t, b); uploads != 0 {
		t.Fatalf("%d uploads stay open", uploads)
	}
}
