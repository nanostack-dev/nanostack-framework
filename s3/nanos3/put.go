package nanos3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/nanostack-dev/nanostack-framework/core/log"
)

const (
	opPut = "put"
	// UnknownSize is the PutOptions.Size of a body whose size is not known.
	UnknownSize int64 = -1
	// DefaultContentType is the type of an object put without one.
	DefaultContentType = "application/octet-stream"
	// abortTimeout bounds the cleanup of a failed upload. The caller's
	// context may have ended already.
	abortTimeout = 10 * time.Second
)

// PutOptions describes the object that Put stores.
type PutOptions struct {
	// Size is the exact size of the body. Put fails with ErrSizeMismatch when
	// the body has another one. UnknownSize reads the body to its end.
	Size int64
	// ContentType is the media type. Empty means DefaultContentType.
	ContentType string
	// IfAbsent stores the object only when the key has none, else Put fails
	// with ErrPreconditionFailed.
	IfAbsent bool
	// IfMatch replaces the object only when it has this ETag.
	IfMatch string
}

func (o PutOptions) conditional() bool { return o.IfAbsent || o.IfMatch != "" }

func (o PutOptions) ifNoneMatch() *string {
	if o.IfAbsent {
		return aws.String("*")
	}
	return nil
}

func (o PutOptions) problem() string {
	switch {
	case o.Size < UnknownSize:
		return "the size is negative"
	case o.Size > maxObject:
		return "the size is over 5 TiB, the limit of S3"
	case o.IfAbsent && o.IfMatch != "":
		return "IfAbsent and IfMatch exclude each other"
	}
	if headerProblem(o.IfMatch) {
		return "IfMatch is not an ETag"
	}
	return contentTypeProblem(o.ContentType)
}

// headerProblem reports whether an HTTP header changes the value on its way.
func headerProblem(value string) bool {
	return strings.ContainsFunc(value, func(r rune) bool { return r < ' ' || r > '~' }) ||
		strings.TrimSpace(value) != value || strings.Contains(value, "  ")
}

// contentTypeProblem refuses what an HTTP header changes on its way: the
// signature of the request would not match.
func contentTypeProblem(contentType string) string {
	if headerProblem(contentType) {
		return "the content type is not a header value"
	}
	return ""
}

// Put stores the bytes of body under key, and replaces an object that has the
// key. The object appears whole or not at all.
//
// A body over Config.PartSize is uploaded in parts, UploadConcurrency at a
// time. Put reads body from the calling goroutine and holds at most
// UploadConcurrency parts in memory. When the upload fails or ctx ends, the
// parts are removed. Put stops between two reads of body; it cannot interrupt a
// Read that blocks.
//
// Put retries when the store is unavailable, except for the last request of a
// conditional Put: a retry could find the object of the first attempt and
// report a conflict. After ErrUnavailable, a conditional Put may have stored
// the object.
func (b *Bucket) Put(ctx context.Context, key string, body io.Reader, opts PutOptions) (Object, error) {
	full, err := b.objectKey(opPut, key, keyProblem)
	if err != nil {
		return Object{}, err
	}
	if why := opts.problem(); why != "" {
		return Object{}, invalid(opPut, key, why)
	}
	if body == nil {
		body = bytes.NewReader(nil)
	}
	if opts.ContentType == "" {
		opts.ContentType = DefaultContentType
	}
	up := &upload{
		bucket: b, key: key, full: full, opts: opts,
		body: &partReader{src: body, size: opts.Size, partSize: b.partSize(opts.Size)},
	}
	etag, err := call(ctx, b, opPut, key, up.run)
	if err != nil {
		return Object{}, err
	}
	return Object{Key: key, Size: up.body.total, ContentType: opts.ContentType, ETag: etag}, nil
}

// partSize returns Config.PartSize, or more when size needs over maxParts of
// them.
func (b *Bucket) partSize(size int64) int64 {
	need := (size + maxParts - 1) / maxParts
	return max(b.cfg.PartSize, (need+mib-1)/mib*mib)
}

// upload is one Put.
type upload struct {
	bucket    *Bucket
	key, full string
	opts      PutOptions
	body      *partReader
}

// run sends the body in one request, or in parts when it does not fit in one.
// It returns the ETag.
func (u *upload) run(ctx context.Context) (string, error) {
	first, last, err := u.nextPart(ctx, nil)
	if err != nil {
		return "", err
	}
	if !last {
		return u.multipart(ctx, first)
	}
	out, err := u.bucket.api.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(u.bucket.cfg.Bucket), Key: aws.String(u.full), Body: bytes.NewReader(first),
		ContentLength: aws.Int64(int64(len(first))), ContentType: aws.String(u.opts.ContentType),
		IfNoneMatch: u.opts.ifNoneMatch(), IfMatch: optional(u.opts.IfMatch),
	}, u.finalOptions()...)
	if err != nil {
		return "", err
	}
	return u.stored(out.ETag)
}

// stored returns the ETag. An answer without one is not the answer of an S3
// store, so the object may not exist.
func (u *upload) stored(etag *string) (string, error) {
	if aws.ToString(etag) == "" {
		return "", &Error{
			Op:     opPut,
			Key:    u.key,
			Kind:   ErrRejected,
			detail: "the answer has no ETag; check the endpoint",
		}
	}
	return *etag, nil
}

// finalOptions are the options of the request that creates the object.
func (u *upload) finalOptions() []func(*s3.Options) {
	if u.opts.conditional() {
		return []func(*s3.Options){withoutRetry}
	}
	return nil
}

// nextPart reads the next part into buf. An error of the caller's reader is
// the cause of the *Error, without a kind: the store did not fail.
func (u *upload) nextPart(ctx context.Context, buf []byte) ([]byte, bool, error) {
	part, last, err := u.body.next(ctx, buf)
	switch {
	case ctx.Err() != nil: // The cause is the failure of another part, if there is one.
		return nil, false, context.Cause(ctx)
	case err == nil:
		return part, last, nil
	case errors.Is(err, ErrSizeMismatch), errors.Is(err, ErrInvalidArgument):
		kind := ErrSizeMismatch
		if errors.Is(err, ErrInvalidArgument) {
			kind = ErrInvalidArgument
		}
		return nil, false, &Error{Op: opPut, Key: u.key, Kind: kind, detail: u.body.mismatch}
	}
	return nil, false, &Error{Op: opPut, Key: u.key, detail: "read the body", cause: err}
}

func (u *upload) multipart(ctx context.Context, first []byte) (string, error) {
	b := u.bucket
	created, err := b.api.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(b.cfg.Bucket), Key: aws.String(u.full), ContentType: aws.String(u.opts.ContentType),
	})
	if err != nil {
		return "", err
	}
	id := aws.ToString(created.UploadId)
	if id == "" {
		return "", &Error{
			Op:     opPut,
			Key:    u.key,
			Kind:   ErrRejected,
			detail: "the answer has no upload ID; check the endpoint",
		}
	}
	completed := false
	defer func() { // Deferred, so a panic of the caller's reader cleans up too.
		if !completed {
			u.abort(ctx, id)
		}
	}()
	parts, err := u.sendParts(ctx, id, first)
	if err != nil {
		return "", err
	}
	out, err := b.api.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(b.cfg.Bucket), Key: aws.String(u.full), UploadId: aws.String(id),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
		IfNoneMatch:     u.opts.ifNoneMatch(), IfMatch: optional(u.opts.IfMatch),
	}, u.finalOptions()...)
	if err != nil {
		return "", err
	}
	completed = true
	return u.stored(out.ETag)
}

// sendParts reads and uploads every part. It returns when no request is in
// progress. The buffers circulate through free, so at most UploadConcurrency
// of them exist.
func (u *upload) sendParts(ctx context.Context, id string, part []byte) ([]types.CompletedPart, error) {
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		parts []types.CompletedPart
	)
	sendCtx, cancel := context.WithCancelCause(ctx)
	defer wg.Wait()
	defer cancel(nil)
	free := make(chan []byte, u.bucket.cfg.UploadConcurrency)
	for range u.bucket.cfg.UploadConcurrency - 1 {
		free <- nil
	}
	last := false
	for number := int32(1); ; number++ {
		data := part
		mu.Lock()
		parts = append(parts, types.CompletedPart{PartNumber: aws.Int32(number)})
		mu.Unlock()
		wg.Go(func() {
			etag, err := u.sendPart(sendCtx, id, number, data)
			if err != nil {
				cancel(err)
				return
			}
			mu.Lock()
			parts[number-1].ETag = etag
			mu.Unlock()
			free <- data
		})
		if last {
			break
		}
		select {
		case <-sendCtx.Done():
			return nil, context.Cause(sendCtx)
		case part = <-free:
		}
		var err error
		if part, last, err = u.nextPart(sendCtx, part); err != nil {
			return nil, err
		}
	}
	wg.Wait()
	if err := context.Cause(sendCtx); err != nil {
		return nil, err
	}
	return parts, nil
}

func (u *upload) sendPart(ctx context.Context, id string, number int32, data []byte) (*string, error) {
	out, err := u.bucket.api.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: aws.String(u.bucket.cfg.Bucket), Key: aws.String(u.full), UploadId: aws.String(id),
		PartNumber: aws.Int32(number), Body: bytes.NewReader(data), ContentLength: aws.Int64(int64(len(data))),
	})
	if err != nil {
		return nil, err
	}
	return out.ETag, nil
}

// abort removes the parts of a failed upload. A store bills them until then,
// so a failure is logged; the bucket's lifecycle rule is the safety net.
func (u *upload) abort(ctx context.Context, id string) {
	b := u.bucket
	abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abortTimeout)
	defer cancel()
	_, err := b.api.AbortMultipartUpload(abortCtx, &s3.AbortMultipartUploadInput{
		Bucket: aws.String(b.cfg.Bucket), Key: aws.String(u.full), UploadId: aws.String(id),
	})
	if err == nil {
		return
	}
	if failure := storeError(abortCtx, "abort", u.key, err); failure.Code != codeNoSuchUpload {
		b.logger.WarnContext(ctx, "the parts of a failed upload stay in the bucket",
			log.Err(failure), slog.String("upload_id", id))
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// partReader cuts a body into parts of partSize bytes and checks its size.
type partReader struct {
	src      io.Reader
	size     int64 // The declared size, or UnknownSize.
	partSize int64
	total    int64
	count    int
	ahead    []byte // One byte read past the last part, to find the end.
	mismatch string
}

// next reads a part into buf, which it grows as needed. last reports that the
// body ends with it.
func (r *partReader) next(ctx context.Context, buf []byte) (part []byte, last bool, err error) {
	src := readerFunc(func(p []byte) (int, error) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}
		return r.src.Read(p)
	})
	if r.count++; r.count > maxParts {
		r.mismatch = fmt.Sprintf("a body over %d bytes needs a declared size", maxParts*r.partSize)
		return nil, false, ErrInvalidArgument
	}
	w := bytes.NewBuffer(buf[:0])
	w.Write(r.ahead)
	r.ahead = nil
	if r.size != UnknownSize {
		// bytes.MinRead more keeps ReadFrom from growing the buffer to
		// find the end.
		w.Grow(int(min(r.partSize, r.size-r.total)) + bytes.MinRead)
	}
	if _, err = w.ReadFrom(io.LimitReader(src, r.partSize-int64(w.Len()))); err != nil {
		return nil, false, err
	}
	r.total += int64(w.Len())
	if int64(w.Len()) < r.partSize {
		last = true
	} else {
		one := make([]byte, 1)
		switch _, err = io.ReadFull(src, one); {
		case errors.Is(err, io.EOF):
			last = true
		case err != nil:
			return nil, false, err
		default:
			r.ahead = one
		}
	}
	over := r.total+int64(len(r.ahead)) > r.size
	if r.size != UnknownSize && (over || last && r.total != r.size) {
		r.mismatch = fmt.Sprintf("declared %d bytes, read %d", r.size, r.total+int64(len(r.ahead)))
		if over {
			r.mismatch += " or more"
		}
		return nil, false, ErrSizeMismatch
	}
	return w.Bytes(), last, nil
}
