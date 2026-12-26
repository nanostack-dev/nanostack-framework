package nanos3

import (
	"context"
	"iter"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/nanostack-dev/nanostack-framework/pkg/functional"
)

const (
	opList = "list"
	// MaxPage is the largest page of List, and the default one.
	MaxPage = 1000
)

// ListOptions selects a page.
type ListOptions struct {
	// Limit is the largest number of objects, up to MaxPage. Zero means
	// MaxPage.
	Limit int
	// Cursor is the Next of the page before. Empty means the first page.
	Cursor string
}

// Page is one page of a listing.
type Page struct {
	// Objects are in the order of their keys. They have no ContentType.
	Objects []Object
	// Next is the Cursor of the next page, or "" on the last one.
	Next string
}

// List returns a page of the objects whose key starts with prefix. An empty
// prefix lists every object under Config.KeyPrefix.
//
// prefix is text, not a folder: "org/1" also matches "org/10/file". End it
// with a slash to list one tenant.
func (b *Bucket) List(ctx context.Context, prefix string, opts ListOptions) (Page, error) {
	full, err := b.listPrefix(opList, prefix)
	if err != nil {
		return Page{}, err
	}
	limit := opts.Limit
	switch {
	case limit < 0 || limit > MaxPage:
		return Page{}, invalid(opList, prefix, "the limit is not between 0 and 1000")
	case limit == 0:
		limit = MaxPage
	}
	out, err := call(ctx, b, opList, "", func(ctx context.Context) (*s3.ListObjectsV2Output, error) {
		return b.api.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket: aws.String(b.cfg.Bucket), Prefix: optional(full),
			MaxKeys:           aws.Int32(int32(limit)), //nolint:gosec // The limit is at most MaxPage.
			ContinuationToken: optional(opts.Cursor),
		})
	})
	if err != nil {
		return Page{}, err
	}
	// Some tools store an empty object to show KeyPrefix as a folder. It has no
	// caller's key.
	named := func(o types.Object) bool { return aws.ToString(o.Key) != b.prefix }
	page := Page{Objects: functional.Slice(out.Contents).FilterMap(named, func(o types.Object) Object {
		key := strings.TrimPrefix(aws.ToString(o.Key), b.prefix)
		return object(key, o.Size, nil, o.ETag, o.LastModified)
	})}
	if aws.ToBool(out.IsTruncated) {
		page.Next = aws.ToString(out.NextContinuationToken)
		if page.Next == "" || page.Next == opts.Cursor {
			return Page{}, &Error{Op: opList, Kind: ErrRejected, detail: "the store gave no cursor for the next page"}
		}
	}
	return page, nil
}

// All ranges over every object whose key starts with prefix, one page at a
// time. It stops after the first error. See List for the prefix.
func (b *Bucket) All(ctx context.Context, prefix string) iter.Seq2[Object, error] {
	return func(yield func(Object, error) bool) {
		var opts ListOptions
		for {
			page, err := b.List(ctx, prefix, opts)
			if err != nil {
				yield(Object{}, err)
				return
			}
			for _, o := range page.Objects {
				if !yield(o, nil) {
					return
				}
			}
			if page.Next == "" {
				return
			}
			opts.Cursor = page.Next
		}
	}
}
