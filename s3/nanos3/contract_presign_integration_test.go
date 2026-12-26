//go:build integration

package nanos3_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

// send sends a presigned request as a client would.
func send(t *testing.T, signed nanos3.SignedRequest, content string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), signed.Method, signed.URL, strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range signed.Headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(got), resp.Header
}

func contractPresignedUpload(t *testing.T, b *nanos3.Bucket) {
	const anySize = 0
	sign := func(key string, size int64, ifAbsent bool) nanos3.SignedRequest {
		signed, err := b.PresignUpload(t.Context(), key, nanos3.UploadOptions{
			Lifetime: time.Minute, ContentType: "image/png", Size: size, AnySize: size == anySize, IfAbsent: ifAbsent,
		})
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
	refused := func(what string, signed nanos3.SignedRequest, content string) {
		t.Helper()
		if status, _, _ := send(t, signed, content); status < 400 || status >= 500 {
			t.Errorf("%s: status %d, want a refusal", what, status)
		}
	}
	bound := sign("bound", 5, false)
	refused("a longer body", bound, "123456")
	refused("a shorter body", bound, "1234")
	other := bound
	other.Headers = map[string]string{"Content-Type": "text/html"}
	refused("another type", other, "12345")
	other.Headers = nil
	refused("no type", other, "12345")
	other = bound
	other.URL = strings.Replace(bound.URL, "/bound?", "/stolen?", 1)
	refused("another key", other, "12345")
	other.URL = strings.Replace(bound.URL, "X-Amz-Expires=60", "X-Amz-Expires=6000", 1)
	refused("a longer life", other, "12345")
	other = bound
	other.Method, other.Headers = http.MethodGet, nil
	refused("another method", other, "")
	for _, key := range []string{"bound", "stolen"} {
		_, err := b.Head(t.Context(), key)
		wantErr(t, "Head after the refused uploads", err, nanos3.ErrNotFound)
	}
	if status, answer, _ := send(t, bound, "12345"); status != http.StatusOK {
		t.Fatalf("the upload = %d %s", status, answer)
	}

	// A header that the service did not sign must not turn the upload into a
	// copy of another tenant's object, or make the object public.
	put(t, b, "victim", "secret")
	for name, value := range map[string]string{"X-Amz-Copy-Source": nanos3.FullKey(b, "victim"), "X-Amz-Acl": "public-read"} {
		other = sign("extra", 5, false)
		other.Headers = map[string]string{"Content-Type": "image/png", name: value}
		refused("an added "+name, other, "12345")
	}

	once := sign("once", 5, true)
	if status, answer, _ := send(t, once, "12345"); status != http.StatusOK {
		t.Fatalf("the upload = %d %s", status, answer)
	}
	if status, _, _ := send(t, once, "67890"); status != http.StatusPreconditionFailed {
		t.Errorf("the second use of an IfAbsent address = %d, want 412", status)
	}
	if got := read(t, b, "once"); got != "12345" {
		t.Errorf("the second use replaced the object with %q", got)
	}

	if status, answer, _ := send(t, sign("open", anySize, false), ""); status != http.StatusOK {
		t.Errorf("an empty upload = %d %s", status, answer)
	}
	if status, answer, _ := send(t, sign("open", anySize, false), "123456789"); status != http.StatusOK {
		t.Errorf("an upload of an open size = %d %s", status, answer)
	}

	for _, tt := range []struct {
		key    string
		limits nanos3.UploadLimits
		want   error
	}{
		{"open", nanos3.UploadLimits{MaxSize: 9, ContentType: "image/png"}, nil},
		{"open", nanos3.UploadLimits{MaxSize: 8}, nanos3.ErrUploadMismatch},
		{"open", nanos3.UploadLimits{ContentType: "image/jpeg"}, nanos3.ErrUploadMismatch},
		{"never uploaded", nanos3.UploadLimits{MaxSize: 9}, nanos3.ErrNotFound},
	} {
		_, err := b.CheckUpload(t.Context(), tt.key, tt.limits)
		wantErr(t, fmt.Sprintf("CheckUpload(%q, %+v)", tt.key, tt.limits), err, tt.want)
	}
}

func contractPresignedDownload(t *testing.T, b *nanos3.Bucket) {
	put(t, b, "page.html", "<script>")
	signed, err := b.PresignDownload(t.Context(), "page.html", nanos3.DownloadOptions{
		Lifetime: time.Minute, Filename: `rapport "é".html`, ContentType: "application/octet-stream",
	})
	if err != nil {
		t.Fatal(err)
	}
	status, content, header := send(t, signed, "")
	if status != http.StatusOK || content != "<script>" || header.Get("Content-Type") != "application/octet-stream" ||
		!strings.HasPrefix(header.Get("Content-Disposition"), "attachment; filename*=utf-8''rapport%20") {
		t.Errorf("the download = %d %q %v", status, content, header)
	}
	other := signed
	other.URL = strings.Replace(signed.URL, "attachment", "inline", 1)
	if status, _, _ = send(t, other, ""); status < 400 {
		t.Errorf("a changed disposition = %d, want a refusal", status)
	}
	missing, err := b.PresignDownload(
		t.Context(),
		"missing",
		nanos3.DownloadOptions{Lifetime: time.Minute, ContentType: "text/plain"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if status, _, _ = send(t, missing, ""); status != http.StatusNotFound {
		t.Errorf("the address of a missing object = %d, want 404", status)
	}
}

func contractExpired(t *testing.T, b *nanos3.Bucket) {
	put(t, b, "a", "1")
	upload, err := b.PresignUpload(t.Context(), "late", nanos3.UploadOptions{
		Lifetime: time.Second, ContentType: "image/png", Size: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	download, err := b.PresignDownload(
		t.Context(),
		"a",
		nanos3.DownloadOptions{Lifetime: time.Second, ContentType: "text/plain"},
	)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(download.ExpiresAt) + 1500*time.Millisecond)
	for _, signed := range []nanos3.SignedRequest{upload, download} {
		if status, _, _ := send(t, signed, "1"); status < 400 || status >= 500 {
			t.Errorf("%s after its life = %d, want a refusal", signed.Method, status)
		}
	}
	_, err = b.Head(t.Context(), "late")
	wantErr(t, "Head of a late upload", err, nanos3.ErrNotFound)
}
