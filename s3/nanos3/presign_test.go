package nanos3_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

func offline(t *testing.T, change func(*nanos3.Config)) *nanos3.Bucket {
	t.Helper()
	return newFake(t, nil).open(t, change)
}

func TestPresignUploadBindsTheRequest(t *testing.T) {
	b := offline(t, func(c *nanos3.Config) { c.PublicEndpoint, c.KeyPrefix = "https://files.example.com", "env" })
	got, err := b.PresignUpload(t.Context(), "org/ü 1.png", nanos3.UploadOptions{
		Lifetime: 5 * time.Minute, ContentType: "image/png", Size: 42, IfAbsent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "files.example.com" || u.EscapedPath() != "/files/env/org/%C3%BC%201.png" ||
		got.Method != http.MethodPut {
		t.Errorf("address = %s %s", got.Method, got)
	}
	if signed := u.Query().Get("X-Amz-SignedHeaders"); signed != "content-length;content-type;host;if-none-match" {
		t.Errorf("signed headers = %q", signed)
	}
	if want := map[string]string{"Content-Type": "image/png", "If-None-Match": "*"}; !maps.Equal(got.Headers, want) {
		t.Errorf("headers = %v, want %v", got.Headers, want)
	}
	if strings.Contains(strings.ToLower(got.URL), "checksum") {
		t.Errorf("the address binds a checksum of an empty body: %s", got.URL)
	}
	if left := time.Until(got.ExpiresAt); left < 4*time.Minute || left > 5*time.Minute {
		t.Errorf("expires in %v, want 5 minutes", left)
	}
	open, err := b.PresignUpload(t.Context(), "a", nanos3.UploadOptions{
		Lifetime: time.Minute, ContentType: "image/png", AnySize: true,
	})
	if err != nil || strings.Contains(open.URL, "content-length") {
		t.Errorf("an unknown size is bound: %v, %v", open, err)
	}
}

func TestASignedRequestDoesNotPrintItsSignature(t *testing.T) {
	got, err := offline(
		t,
		nil,
	).PresignDownload(t.Context(), "a", nanos3.DownloadOptions{Lifetime: time.Minute, ContentType: "video/webm"})
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", slog.Any("request", got))
	for _, text := range []string{fmt.Sprint(got), fmt.Sprintf("%+v %#v %q %s", got, got, got, &got), log.String()} {
		if strings.Contains(text, "Signature") || !strings.Contains(text, "/files/a?") {
			t.Errorf("printed %s", text)
		}
	}
	raw, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(raw), "X-Amz-Signature") {
		t.Errorf("JSON = %s, %v: the client needs the whole address", raw, err)
	}
}

func TestPresignRefusesAnAddressThatCannotWork(t *testing.T) {
	b := offline(t, nil)
	good := nanos3.UploadOptions{Lifetime: time.Minute, ContentType: "image/png", Size: 1}
	for name, change := range map[string]func(*nanos3.UploadOptions){
		"no lifetime":   func(o *nanos3.UploadOptions) { o.Lifetime = 0 },
		"long lifetime": func(o *nanos3.UploadOptions) { o.Lifetime = 8 * 24 * time.Hour },
		"no type":       func(o *nanos3.UploadOptions) { o.ContentType = "" },
		"header split":  func(o *nanos3.UploadOptions) { o.ContentType = "a/b\r\nx: y" },
		"no size":       func(o *nanos3.UploadOptions) { o.Size = 0 },
		"negative size": func(o *nanos3.UploadOptions) { o.Size = -1 },
		"two sizes":     func(o *nanos3.UploadOptions) { o.AnySize = true },
	} {
		opts := good
		change(&opts)
		if _, err := b.PresignUpload(t.Context(), "a", opts); !errors.Is(err, nanos3.ErrInvalidArgument) {
			t.Errorf("%s: PresignUpload = %v, want ErrInvalidArgument", name, err)
		}
	}
	if _, err := b.PresignUpload(t.Context(), "a/../b", good); !errors.Is(err, nanos3.ErrInvalidArgument) {
		t.Errorf("PresignUpload of a key outside = %v", err)
	}
	if _, err := b.PresignDownload(
		t.Context(),
		"a",
		nanos3.DownloadOptions{},
	); !errors.Is(
		err,
		nanos3.ErrInvalidArgument,
	) {
		t.Errorf("PresignDownload without a lifetime = %v", err)
	}
}

func TestPathStyleOffPutsTheBucketInTheHost(t *testing.T) {
	b := offline(t, func(c *nanos3.Config) { c.PublicEndpoint = "https://s3.example.com/api" })
	path, err := b.PresignDownload(
		t.Context(),
		"a/b",
		nanos3.DownloadOptions{Lifetime: time.Minute, ContentType: "video/webm"},
	)
	if err != nil || !strings.HasPrefix(path.URL, "https://s3.example.com/api/files/a/b?") {
		t.Errorf("path style = %v, %v", path, err)
	}
	f := newFake(t, nil)
	cfg := settings(strings.Replace(f.URL, "127.0.0.1", "localhost", 1))
	cfg.PublicEndpoint, cfg.PathStyle, cfg.Required, cfg.MaxAttempts = "https://s3.example.com", false, false, 1
	b, err = nanos3.NewBucket(t.Context(), cfg, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	host, err := b.PresignDownload(
		t.Context(),
		"a/b",
		nanos3.DownloadOptions{Lifetime: time.Minute, ContentType: "video/webm"},
	)
	if err != nil || !strings.HasPrefix(host.URL, "https://files.s3.example.com/a/b?") {
		t.Errorf("host style = %v, %v", host, err)
	}
}

func TestAnAddressThatABrowserShowsRunsNoScript(t *testing.T) {
	b := offline(t, nil)
	for contentType, want := range map[string]bool{
		"video/webm; codecs=vp9": true, "image/png": true, "audio/mpeg": true, "text/plain; charset=utf-8": true,
		"application/json": true,
		"":                 false, "text/html": false, "image/svg+xml": false, "IMAGE/SVG+XML": false, "text/xml": false,
		"application/xhtml+xml": false, "application/pdf": false, "text/javascript": false, "nonsense": false,
	} {
		_, err := b.PresignDownload(
			t.Context(),
			"a",
			nanos3.DownloadOptions{Lifetime: time.Minute, ContentType: contentType},
		)
		if (err == nil) != want {
			t.Errorf("PresignDownload shown as %q = %v, want accepted %v", contentType, err, want)
		}
		_, err = b.PresignDownload(t.Context(), "a", nanos3.DownloadOptions{
			Lifetime: time.Minute, ContentType: contentType, Filename: "a.html",
		})
		if err != nil {
			t.Errorf("PresignDownload saved as %q = %v", contentType, err)
		}
	}
}
