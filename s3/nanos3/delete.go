package nanos3

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/nanostack-dev/nanostack-framework/pkg/functional"
)

const (
	opDelete = "delete"
	opCopy   = "copy"
	// deleteBatch is the S3 limit of one DeleteObjects request.
	deleteBatch = 1000
)

// Delete removes an object. A key without an object is a success.
func (b *Bucket) Delete(ctx context.Context, key string) error {
	full, err := b.objectKey(opDelete, key, storedKeyProblem)
	if err != nil {
		return err
	}
	_, err = call(ctx, b, opDelete, key, func(ctx context.Context) (*s3.DeleteObjectOutput, error) {
		return b.api.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(b.cfg.Bucket), Key: aws.String(full)})
	})
	if errors.Is(err, ErrNotFound) {
		return nil // Some stores answer 404, S3 answers 204.
	}
	return err
}

// DeleteError is the error of DeleteMany. errors.Is and errors.As reach each
// failure.
type DeleteError struct {
	// Failed has one *Error for each key that may still have an object.
	Failed []*Error
}

// Error describes the first failure.
func (e *DeleteError) Error() string {
	return fmt.Sprintf("nanos3: %d keys not deleted, first: %v", len(e.Failed), e.Failed[0])
}

// Unwrap returns the failures.
func (e *DeleteError) Unwrap() []error {
	return functional.Slice(e.Failed).Map(func(f *Error) error { return f })
}

// DeleteMany removes objects, 1000 in each request. A key without an object is
// a success. When the store refuses some keys, it removes the others and returns
// a *DeleteError. It stops at a request that fails. It sends nothing when a key
// is not valid.
func (b *Bucket) DeleteMany(ctx context.Context, keys []string) error {
	callerKeys := make(map[string]string, len(keys))
	for _, key := range keys {
		full, err := b.objectKey(opDelete, key, storedKeyProblem)
		if err != nil {
			return err
		}
		callerKeys[full] = key
	}
	if failed := b.deleteAll(ctx, callerKeys); len(failed) > 0 {
		return &DeleteError{Failed: failed}
	}
	return nil
}

// deleteAll removes objects, given as the key in the bucket to the caller's
// key, and returns the failures.
func (b *Bucket) deleteAll(ctx context.Context, callerKeys map[string]string) []*Error {
	fulls := make([]string, 0, len(callerKeys))
	for full := range callerKeys {
		fulls = append(fulls, full)
	}
	slices.Sort(fulls)
	var failed []*Error
	for len(fulls) > 0 {
		batch := fulls[:min(len(fulls), deleteBatch)]
		refused, err := b.deleteBatch(ctx, batch, callerKeys)
		if err != nil { // The next request would fail too, after all its attempts.
			return append(failed, functional.Slice(fulls).Map(func(full string) *Error {
				e := *err
				e.Op, e.Key = opDelete, callerKeys[full]
				return &e
			})...)
		}
		failed = append(failed, refused...)
		fulls = fulls[len(batch):]
	}
	return failed
}

// deleteBatch sends one request. It returns the keys that the store refused, or
// the error of the whole request.
func (b *Bucket) deleteBatch(
	ctx context.Context, fulls []string, callerKeys map[string]string,
) ([]*Error, *Error) {
	objects := functional.Slice(fulls).Map(func(full string) types.ObjectIdentifier {
		return types.ObjectIdentifier{Key: aws.String(full)}
	})
	out, err := call(ctx, b, "delete_many", "", func(ctx context.Context) (*s3.DeleteObjectsOutput, error) {
		return b.api.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(b.cfg.Bucket), Delete: &types.Delete{Objects: objects, Quiet: aws.Bool(true)},
		}, withContentMD5)
	})
	if failure, ok := errors.AsType[*Error](err); ok {
		return nil, failure
	}
	var failed []*Error
	for _, e := range out.Errors {
		code := aws.ToString(e.Code)
		kind := kindOf(0, code, false)
		if errors.Is(kind, ErrNotFound) {
			continue
		}
		failed = append(failed, &Error{
			Op: opDelete, Key: callerKeys[aws.ToString(e.Key)], Kind: kind, Code: code, detail: aws.ToString(e.Message),
		})
	}
	return failed, nil
}

// withContentMD5 sends the checksum that DeleteObjects needs as Content-MD5,
// which every store knows, in place of the SDK's CRC32 header.
func withContentMD5(o *s3.Options) {
	o.APIOptions = append(slices.Clone(o.APIOptions), func(stack *middleware.Stack) error {
		if _, err := stack.Finalize.Remove("AWSChecksum:ComputeInputPayloadChecksum"); err != nil {
			return err
		}
		return smithyhttp.AddContentChecksumMiddleware(stack)
	})
}

// Copy copies an object to another key of the bucket, in the store, with its
// content type. S3 copies up to 5 GiB in one request; a larger object fails
// with ErrRejected.
func (b *Bucket) Copy(ctx context.Context, from, to string) error {
	source, err := b.objectKey(opCopy, from, storedKeyProblem)
	if err != nil {
		return err
	}
	target, err := b.objectKey(opCopy, to, keyProblem)
	if err != nil {
		return err
	}
	_, err = call(ctx, b, opCopy, from, func(ctx context.Context) (*s3.CopyObjectOutput, error) {
		return b.api.CopyObject(ctx, &s3.CopyObjectInput{
			Bucket: aws.String(b.cfg.Bucket), Key: aws.String(target),
			CopySource: aws.String(b.cfg.Bucket + "/" + escapeKey(source)),
		})
	})
	return err
}

// escapeKey percent-encodes a key for the copy source header, which the SDK
// sends as given. A store may read a plain "+" as a space.
func escapeKey(key string) string {
	return strings.ReplaceAll(strings.ReplaceAll(url.QueryEscape(key), "+", "%20"), "%2F", "/")
}
