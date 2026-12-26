// Package nanos3 is the nano module for object storage: one bucket of any
// store that speaks the S3 API, such as Cloudflare R2, AWS S3 or the
// versitygw container of a developer's machine.
//
// A service lists Module in its manifest and puts Config in its own Config
// under the section it chooses:
//
//	type Config struct {
//		Storage nanos3.Config `config:"storage"`
//	}
//
// NewBucket gives a *Bucket. It puts, gets, lists and deletes objects by key,
// and signs short-lived upload and download addresses for a client that must
// not hold the storage key. Errors carry the kinds of this package (ErrNotFound,
// ErrUnavailable and the others) and no type of the AWS SDK.
//
// The package is in the module github.com/nanostack-dev/nanostack-framework/s3,
// so a service without object storage does not resolve the SDK.
package nanos3
