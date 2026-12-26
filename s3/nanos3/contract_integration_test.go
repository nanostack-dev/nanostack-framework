//go:build integration

package nanos3_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/nanostack-framework/core/secret"
	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
	"github.com/nanostack-dev/nanostack-framework/s3/s3test"
)

// TestContract is what a store must do for this module to keep its promises.
// It runs against the local container, or against the store that S3_TEST_*
// names. Run it on a provider before the first production write.
func TestContract(t *testing.T) {
	for name, test := range map[string]func(*testing.T, *nanos3.Bucket){
		"put, get, head, delete": contractObject,
		"odd keys":               contractKeys,
		"ranges":                 contractRanges,
		"conditions":             contractConditions,
		"parts":                  contractParts,
		"listing":                contractListing,
		"delete many":            contractDeleteMany,
		"copy":                   contractCopy,
		"expire":                 contractExpire,
		"presigned upload":       contractPresignedUpload,
		"presigned download":     contractPresignedDownload,
		"expired address":        contractExpired,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, s3test.Bucket(t))
		})
	}
	t.Run("wrong secret", func(t *testing.T) {
		t.Parallel()
		cfg := s3test.Config(t)
		cfg.SecretAccessKey = secret.New(strings.Repeat("0", 64))
		_, err := nanos3.NewBucket(t.Context(), cfg, discard(), nil)
		if !errors.Is(err, nanos3.ErrAccessDenied) {
			t.Fatalf("NewBucket = %v, want ErrAccessDenied", err)
		}
	})
	t.Run("missing bucket", func(t *testing.T) {
		t.Parallel()
		cfg := s3test.Config(t)
		cfg.Bucket = "nanostack-no-such-bucket-7f3a"
		_, err := nanos3.NewBucket(t.Context(), cfg, discard(), nil)
		// A key that is limited to one bucket gets "access denied" for another.
		if !errors.Is(err, nanos3.ErrBucketNotFound) && !errors.Is(err, nanos3.ErrAccessDenied) {
			t.Fatalf("NewBucket = %v, want ErrBucketNotFound", err)
		}
	})
}

func put(t *testing.T, b *nanos3.Bucket, key, content string) nanos3.Object {
	t.Helper()
	o, err := b.Put(
		t.Context(),
		key,
		strings.NewReader(content),
		nanos3.PutOptions{Size: int64(len(content)), ContentType: "text/plain"},
	)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func read(t *testing.T, b *nanos3.Bucket, key string) string {
	t.Helper()
	r, err := b.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	content, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s = %v, want %v", what, err, want)
	}
}

func contractObject(t *testing.T, b *nanos3.Bucket) {
	for _, content := range []string{"hello", ""} {
		stored := put(t, b, "a/file.txt", content)
		if got := read(t, b, "a/file.txt"); got != content {
			t.Errorf("content = %q, want %q", got, content)
		}
		got, err := b.Head(t.Context(), "a/file.txt")
		if err != nil {
			t.Fatal(err)
		}
		if got.Key != "a/file.txt" || got.Size != int64(len(content)) || got.ContentType != "text/plain" ||
			got.ETag == "" || got.ETag != stored.ETag || time.Since(got.LastModified).Abs() > time.Hour {
			t.Errorf("Head = %+v after Put = %+v", got, stored)
		}
	}
	if _, err := b.Put(t.Context(), "typeless", nil, nanos3.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Head(t.Context(), "typeless"); err != nil || got.ContentType != nanos3.DefaultContentType {
		t.Errorf("Head = %+v, %v, want the default type", got, err)
	}
	for range 2 { // The second time, the key has no object.
		if err := b.Delete(t.Context(), "a/file.txt"); err != nil {
			t.Fatal(err)
		}
	}
	_, err := b.Head(t.Context(), "a/file.txt")
	wantErr(t, "Head of a deleted object", err, nanos3.ErrNotFound)
	_, err = b.Get(t.Context(), "a/file.txt")
	wantErr(t, "Get of a deleted object", err, nanos3.ErrNotFound)
}

func oddKeys() []string {
	return []string{
		"with space/a b.png", "ünï/日本語/🎉.png", "signs/a+b&c=d?e#f;g,h@i:j!k~l*(m)'n", `quote"<x>&amp;`,
		"percent/%20%2F%", "dots/...", "dots/..a", "dots/.hidden", "folder/" + strings.Repeat("long/", 180) + "end",
		"segment/" + strings.Repeat("s", 255), "-dash", "e\u0301 decomposed", "\u00e9 composed",
	}
}

func contractKeys(t *testing.T, b *nanos3.Bucket) {
	keys := oddKeys()
	for i, key := range keys {
		put(t, b, key, fmt.Sprint("content ", i))
	}
	var listed []string
	for o, err := range b.All(t.Context(), "") {
		if err != nil {
			t.Fatal(err)
		}
		listed = append(listed, o.Key)
	}
	slices.Sort(listed)
	if want := slices.Sorted(slices.Values(keys)); !slices.Equal(listed, want) {
		t.Errorf("listed %q\nwant   %q", listed, want)
	}
	for i, key := range keys {
		if got, want := read(t, b, key), fmt.Sprint("content ", i); got != want {
			t.Errorf("%q holds %q, want %q", key, got, want)
		}
		if err := b.Copy(t.Context(), key, "copy"); err != nil {
			t.Errorf("Copy(%q) = %v", key, err)
		} else if got, want := read(t, b, "copy"), fmt.Sprint("content ", i); got != want {
			t.Errorf("the copy of %q holds %q, want %q", key, got, want)
		}
		signed, err := b.PresignDownload(
			t.Context(),
			key,
			nanos3.DownloadOptions{Lifetime: time.Minute, ContentType: "text/plain"},
		)
		if err != nil {
			t.Fatal(err)
		}
		if status, got, _ := send(t, signed, ""); status != http.StatusOK || got != fmt.Sprint("content ", i) {
			t.Errorf("the address of %q gives %d %q", key, status, got)
		}
	}
	if err := b.DeleteMany(t.Context(), append(keys, "copy")); err != nil {
		t.Fatal(err)
	}
	if page, err := b.List(t.Context(), "", nanos3.ListOptions{}); err != nil || len(page.Objects) != 0 {
		t.Errorf("after DeleteMany the bucket holds %+v, %v", page.Objects, err)
	}
}

func contractRanges(t *testing.T, b *nanos3.Bucket) {
	put(t, b, "digits", "0123456789")
	for _, tt := range []struct {
		r    nanos3.Range
		want string
	}{
		{nanos3.Range{}, "0123456789"}, {nanos3.Range{Offset: 7}, "789"},
		{nanos3.Range{Offset: 2, Length: 3}, "234"}, {nanos3.Range{Offset: 8, Length: 100}, "89"},
	} {
		r, err := b.GetRange(t.Context(), "digits", tt.r)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || string(got) != tt.want || r.Size != 10 || r.Length != int64(len(tt.want)) {
			t.Errorf("GetRange(%+v) = %q size %d length %d, %v, want %q", tt.r, got, r.Size, r.Length, err, tt.want)
		}
	}
	_, err := b.GetRange(t.Context(), "digits", nanos3.Range{Offset: 10})
	wantErr(t, "GetRange past the end", err, nanos3.ErrInvalidRange)
}

func contractConditions(t *testing.T, b *nanos3.Bucket) {
	absent := nanos3.PutOptions{Size: 1, IfAbsent: true}
	first, err := b.Put(t.Context(), "a", body("1"), absent)
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.Put(t.Context(), "a", body("2"), absent)
	wantErr(t, "a second Put with IfAbsent", err, nanos3.ErrPreconditionFailed)
	second, err := b.Put(t.Context(), "a", body("3"), nanos3.PutOptions{Size: 1, IfMatch: first.ETag})
	if err != nil || second.ETag == first.ETag {
		t.Fatalf("Put with the current ETag = %+v, %v", second, err)
	}
	_, err = b.Put(t.Context(), "a", body("4"), nanos3.PutOptions{Size: 1, IfMatch: first.ETag})
	wantErr(t, "Put with an old ETag", err, nanos3.ErrPreconditionFailed)
	if got := read(t, b, "a"); got != "3" {
		t.Errorf("content = %q, want 3", got)
	}
}

// contractParts uploads an object of several parts, with a declared and with
// an unknown size, and one of exactly one part.
func contractParts(t *testing.T, b *nanos3.Bucket) {
	content := make([]byte, 20<<20+7)
	for i := range content {
		content[i] = byte(i * 31 >> 7)
	}
	for name, tt := range map[string]struct {
		length int
		opts   nanos3.PutOptions
	}{
		"declared": {len(content), nanos3.PutOptions{Size: int64(len(content)), ContentType: "video/webm"}},
		"unknown":  {len(content), nanos3.PutOptions{Size: nanos3.UnknownSize, ContentType: "video/webm"}},
		"one part": {8 << 20, nanos3.PutOptions{Size: nanos3.UnknownSize, ContentType: "video/webm"}},
	} {
		want := content[:tt.length]
		stored, err := b.Put(t.Context(), name, bytes.NewReader(want), tt.opts)
		if err != nil {
			t.Fatal(err)
		}
		head, err := b.Head(t.Context(), name)
		if err != nil || head.Size != int64(tt.length) || head.ETag != stored.ETag || head.ContentType != "video/webm" {
			t.Errorf("%s: Head = %+v, %v after Put = %+v", name, head, err, stored)
		}
		if got := sha256.Sum256([]byte(read(t, b, name))); got != sha256.Sum256(want) {
			t.Errorf("%s: the content changed", name)
		}
	}
	conditional := nanos3.PutOptions{Size: int64(len(content)), IfAbsent: true}
	_, err := b.Put(t.Context(), "declared", bytes.NewReader(content), conditional)
	wantErr(t, "Put in parts with IfAbsent", err, nanos3.ErrPreconditionFailed)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := io.MultiReader(bytes.NewReader(content[:12<<20]), callReader{cancel}, bytes.NewReader(content[12<<20:]))
	_, err = b.Put(ctx, "cancelled", stopped, nanos3.PutOptions{Size: int64(len(content))})
	wantErr(t, "a cancelled Put", err, context.Canceled)
	_, err = b.Head(t.Context(), "cancelled")
	wantErr(t, "Head of a cancelled upload", err, nanos3.ErrNotFound)
}

func contractListing(t *testing.T, b *nanos3.Bucket) {
	want := []string{"org/1/a", "org/1/b", "org/1/c", "org/1/d", "org/1/e"}
	for _, key := range append([]string{"org/10/x", "other"}, want...) {
		put(t, b, key, key)
	}
	var got []string
	var pages int
	for opts := (nanos3.ListOptions{Limit: 2}); ; pages++ {
		page, err := b.List(t.Context(), "org/1/", opts)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range page.Objects {
			if o.Size != int64(len(o.Key)) || o.ETag == "" || o.LastModified.IsZero() {
				t.Errorf("listed %+v", o)
			}
			got = append(got, o.Key)
		}
		if opts.Cursor = page.Next; page.Next == "" {
			break
		}
	}
	if !slices.Equal(got, want) || pages != 2 {
		t.Errorf("listed %q in %d pages, want %q in 3", got, pages+1, want)
	}
	if page, err := b.List(t.Context(), "nothing/", nanos3.ListOptions{}); err != nil || len(page.Objects) != 0 {
		t.Errorf("List of nothing = %+v, %v", page, err)
	}
}

func contractDeleteMany(t *testing.T, b *nanos3.Bucket) {
	put(t, b, "a", "1")
	put(t, b, "b", "2")
	put(t, b, "keep", "3")
	keys := []string{"a", "b", "b", "never existed"}
	for i := range 1000 { // A second request.
		keys = append(keys, fmt.Sprint("absent/", i))
	}
	if err := b.DeleteMany(t.Context(), keys); err != nil {
		t.Fatal(err)
	}
	page, err := b.List(t.Context(), "", nanos3.ListOptions{})
	if err != nil || len(page.Objects) != 1 || page.Objects[0].Key != "keep" {
		t.Errorf("left %+v, %v, want keep", page.Objects, err)
	}
	if err = b.DeleteMany(t.Context(), nil); err != nil {
		t.Errorf("DeleteMany of nothing = %v", err)
	}
}

func contractCopy(t *testing.T, b *nanos3.Bucket) {
	put(t, b, "from", "content")
	if err := b.Copy(t.Context(), "from", "to/copy"); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Head(t.Context(), "to/copy"); err != nil || got.ContentType != "text/plain" || got.Size != 7 {
		t.Errorf("the copy = %+v, %v", got, err)
	}
	wantErr(t, "Copy of a missing object", b.Copy(t.Context(), "missing", "to/other"), nanos3.ErrNotFound)
}

// contractExpire stores more objects than a page holds, so the listing goes on
// from a key that Expire deleted.
func contractExpire(t *testing.T, b *nanos3.Bucket) {
	const old = nanos3.MaxPage + 5
	var wg sync.WaitGroup
	for worker := range 16 {
		wg.Go(func() {
			for i := worker; i < old; i += 16 {
				if _, err := b.Put(t.Context(), fmt.Sprintf("org/%04d", i), nil, nanos3.PutOptions{}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	put(t, b, "other/old", "1")
	nanos3.StartUpload(t, b, "org/unfinished")
	time.Sleep(2 * time.Second) // Some stores keep whole seconds.
	mark := time.Now()
	time.Sleep(2 * time.Second)
	put(t, b, "org/new", "1")
	nanos3.StartUpload(t, b, "org/started")

	_, err := b.Expire(t.Context(), "org/", time.Now().Add(time.Hour))
	wantErr(t, "Expire of a time to come", err, nanos3.ErrInvalidArgument)
	if n, expireErr := b.Expire(t.Context(), "org/", mark); expireErr != nil || n != old {
		t.Errorf("Expire = %d, %v, want %d", n, expireErr, old)
	}
	page, err := b.List(t.Context(), "", nanos3.ListOptions{})
	if err != nil || len(page.Objects) != 2 || page.Objects[0].Key != "org/new" || page.Objects[1].Key != "other/old" {
		t.Errorf("left %+v, %v, want org/new and other/old", page.Objects, err)
	}
	if uploads := nanos3.OpenUploads(t, b); uploads != 1 {
		t.Errorf("%d uploads stay open, want the new one", uploads)
	}
	if _, err = b.Expire(t.Context(), "", time.Now()); err != nil { // Clean up the other upload.
		t.Error(err)
	}
}
