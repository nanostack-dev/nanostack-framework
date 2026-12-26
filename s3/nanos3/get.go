package nanos3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const opGet = "get"

// Range is a part of an object, from Offset. A zero Length means to the end.
type Range struct {
	Offset int64
	Length int64
}

// Reader is the content of an object. Close it: an open Reader holds a
// connection.
type Reader struct {
	// Object is the object. Its Size is that of the whole object, also when
	// the Reader gives a range.
	Object
	// Length is how many bytes the Reader gives.
	Length int64

	body io.ReadCloser
	ctx  context.Context //nolint:containedctx // The caller's context of Get, to tell its end from a failure.
}

// Read reads the content. A connection that breaks gives ErrUnavailable, never
// a short content without an error.
func (r *Reader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if err == nil || errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return n, err
	}
	return n, readError(r.ctx, opGet, r.Key, err)
}

// Close ends the download.
func (r *Reader) Close() error { return r.body.Close() }

// Get opens the content of an object. ctx must live until the Reader is
// closed. A download has no total time limit; a read that gives nothing for
// Config.RequestTimeout fails.
func (b *Bucket) Get(ctx context.Context, key string) (*Reader, error) {
	return b.get(ctx, key, nil)
}

// GetRange opens a part of an object. The Reader gives fewer than r.Length
// bytes when the object ends before. It fails with ErrInvalidRange when the
// object has no byte at r.Offset.
func (b *Bucket) GetRange(ctx context.Context, key string, r Range) (*Reader, error) {
	if r.Offset < 0 || r.Length < 0 || r.Length > math.MaxInt64-r.Offset {
		return nil, invalid(opGet, key, "the range is negative or too large")
	}
	header := fmt.Sprintf("bytes=%d-", r.Offset)
	if r.Length > 0 {
		header += strconv.FormatInt(r.Offset+r.Length-1, 10)
	}
	return b.get(ctx, key, &header)
}

func (b *Bucket) get(ctx context.Context, key string, byteRange *string) (*Reader, error) {
	full, err := b.objectKey(opGet, key, storedKeyProblem)
	if err != nil {
		return nil, err
	}
	out, err := call(ctx, b, opGet, key, func(ctx context.Context) (*s3.GetObjectOutput, error) {
		return b.api.GetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(b.cfg.Bucket), Key: aws.String(full), Range: byteRange,
		})
	})
	if err != nil {
		return nil, err
	}
	r := &Reader{
		Object: object(key, out.ContentLength, out.ContentType, out.ETag, out.LastModified),
		body:   out.Body,
		ctx:    ctx,
	}
	r.Length = r.Size
	if byteRange != nil {
		size, ok := wholeSize(aws.ToString(out.ContentRange))
		if !ok {
			_ = out.Body.Close()
			return nil, &Error{Op: opGet, Key: key, Kind: ErrRejected, detail: "the store ignored the range"}
		}
		r.Size = size
	}
	return r, nil
}

// wholeSize returns the object size of a Content-Range such as bytes 0-4/10.
func wholeSize(contentRange string) (int64, bool) {
	_, size, ok := strings.Cut(contentRange, "/")
	n, err := strconv.ParseInt(size, 10, 64)
	return n, ok && err == nil
}

// Head describes an object without its content.
func (b *Bucket) Head(ctx context.Context, key string) (Object, error) {
	return b.head(ctx, "head", key)
}

func (b *Bucket) head(ctx context.Context, op, key string) (Object, error) {
	full, err := b.objectKey(op, key, storedKeyProblem)
	if err != nil {
		return Object{}, err
	}
	out, err := call(ctx, b, op, key, func(ctx context.Context) (*s3.HeadObjectOutput, error) {
		return b.api.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(b.cfg.Bucket), Key: aws.String(full)})
	})
	if err != nil {
		return Object{}, err
	}
	return object(key, out.ContentLength, out.ContentType, out.ETag, out.LastModified), nil
}

func object(key string, size *int64, contentType, etag *string, modified *time.Time) Object {
	return Object{
		Key: key, Size: aws.ToInt64(size), ContentType: aws.ToString(contentType),
		ETag: aws.ToString(etag), LastModified: aws.ToTime(modified),
	}
}
