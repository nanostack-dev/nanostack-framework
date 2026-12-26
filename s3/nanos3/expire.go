package nanos3

import (
	"context"
	"errors"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const opExpire = "expire"

// Expire deletes the objects whose key starts with prefix and that were last
// stored before the given time, and returns how many. It also removes the parts
// of the uploads that started before then and never ended.
//
// It is for a store without lifecycle rules, such as a server's own disk: the
// service calls it from its scheduler. Two replicas may call it at once. With a
// provider, a lifecycle rule does the same without reading the listing.
//
// Expire goes on after a key that fails and returns a *DeleteError with those
// keys. An object that is replaced while Expire runs may be deleted, so do not
// use a key again. A time in the future is refused. See List for the prefix.
func (b *Bucket) Expire(ctx context.Context, prefix string, before time.Time) (int, error) {
	if before.After(time.Now()) {
		return 0, invalid(opExpire, prefix, "the time is in the future")
	}
	deleted := 0
	var failed []*Error
	for opts := (ListOptions{}); ; {
		page, err := b.List(ctx, prefix, opts)
		if err != nil {
			return deleted, err
		}
		old := map[string]string{} // Keys from the store, so they need no check.
		for _, o := range page.Objects {
			if o.LastModified.Before(before) {
				old[b.prefix+o.Key] = o.Key
			}
		}
		failures := b.deleteAll(ctx, old)
		failed = append(failed, failures...)
		deleted += len(old) - len(failures)
		if len(failures) > 0 && len(failures) == len(old) {
			return deleted, &DeleteError{Failed: failed} // Nothing can be deleted.
		}
		if page.Next == "" {
			break
		}
		opts.Cursor = page.Next
	}
	if err := b.expireUploads(ctx, prefix, before); err != nil {
		return deleted, err
	}
	if len(failed) > 0 {
		return deleted, &DeleteError{Failed: failed}
	}
	return deleted, nil
}

// expireUploads aborts the multipart uploads that started before the given
// time.
func (b *Bucket) expireUploads(ctx context.Context, prefix string, before time.Time) error {
	in := &s3.ListMultipartUploadsInput{Bucket: aws.String(b.cfg.Bucket), Prefix: optional(b.prefix + prefix)}
	for {
		out, err := call(ctx, b, opExpire, "", func(ctx context.Context) (*s3.ListMultipartUploadsOutput, error) {
			return b.api.ListMultipartUploads(ctx, in)
		})
		if err != nil {
			return err
		}
		for _, u := range out.Uploads {
			if u.Initiated == nil || !u.Initiated.Before(before) {
				continue
			}
			_, err = call(ctx, b, opExpire, "", func(ctx context.Context) (*s3.AbortMultipartUploadOutput, error) {
				return b.api.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
					Bucket: aws.String(b.cfg.Bucket), Key: u.Key, UploadId: u.UploadId,
				})
			})
			if failure, ok := errors.AsType[*Error](err); ok && failure.Code != codeNoSuchUpload {
				return err
			}
		}
		if !aws.ToBool(out.IsTruncated) || out.NextKeyMarker == nil {
			return nil
		}
		in.KeyMarker, in.UploadIdMarker = out.NextKeyMarker, out.NextUploadIdMarker
	}
}
