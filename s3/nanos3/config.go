package nanos3

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/nanostack-dev/nanostack-framework/core/secret"
)

// The limits that every S3 store shares.
const (
	mib         = 1 << 20
	minPartSize = 5 * mib
	maxPartSize = 1 << 30
	maxParts    = 10_000
	maxObject   = 5 << 40
	maxAttempts = 10
	maxUploads  = 32
)

// The defaults of Config.
const (
	defaultRegion            = "us-east-1"
	defaultPartSize          = 8 * mib
	defaultUploadConcurrency = 3
	defaultRequestTimeout    = time.Minute
	defaultMaxAttempts       = 3
)

// Config is the bucket and how to reach it. NewBucket reports every wrong
// setting at once.
//
// NewBucket defaults a zero Region, PartSize, UploadConcurrency,
// RequestTimeout and MaxAttempts. Start a Config built by hand from
// DefaultConfig, so PathStyle and Required get their defaults too.
type Config struct {
	// Endpoint is the URL of the S3 API that the service calls, without the bucket.
	Endpoint string `config:"endpoint" json:"endpoint"`
	// PublicEndpoint is the URL of the same store as a client outside the service reaches it. Presigned addresses use it. Empty means Endpoint.
	PublicEndpoint string `config:"public_endpoint,optional" json:"public_endpoint"`
	// Region is the region that signs the requests. Cloudflare R2 accepts us-east-1 and auto.
	Region string `config:"region" default:"us-east-1" json:"region"`
	// Bucket is the bucket name. The bucket must exist.
	Bucket string `config:"bucket" json:"bucket"`
	// AccessKeyID names the storage key.
	AccessKeyID string `config:"access_key_id" json:"access_key_id"`
	// SecretAccessKey is the secret of the storage key.
	SecretAccessKey secret.Secret `config:"secret_access_key" json:"secret_access_key"`
	// PathStyle puts the bucket in the path (host/bucket/key), not in the host name (bucket.host/key).
	PathStyle bool `config:"path_style" default:"true" json:"path_style"`
	// KeyPrefix is put before every key, with a slash. The keys that a Bucket takes and returns do not have it.
	KeyPrefix string `config:"key_prefix,optional" json:"key_prefix"`
	// Required says that the service cannot serve without the store. When false, a store that does not answer neither fails the start nor /readyz.
	Required bool `config:"required" default:"true" json:"required"`
	// PartSize is the size in bytes of one upload request. A larger object is uploaded in parts of this size.
	PartSize int64 `config:"part_size" default:"8388608" validate:"min=5242880,max=1073741824" json:"part_size"`
	// UploadConcurrency is how many parts of one object are uploaded, and held in memory, at a time.
	UploadConcurrency int `config:"upload_concurrency" default:"3" validate:"min=1,max=32" json:"upload_concurrency"`
	// RequestTimeout bounds one attempt of one request, and one read of a download that stalls.
	RequestTimeout time.Duration `config:"request_timeout" default:"1m" json:"request_timeout"`
	// MaxAttempts is how many times a request is sent when the store is unavailable.
	MaxAttempts int `config:"max_attempts" default:"3" validate:"min=1,max=10" json:"max_attempts"`
}

// DefaultConfig returns the Config of the default: tags. The endpoint, the
// bucket and the key stay empty.
func DefaultConfig() Config {
	return Config{
		Region:            defaultRegion,
		PathStyle:         true,
		Required:          true,
		PartSize:          defaultPartSize,
		UploadConcurrency: defaultUploadConcurrency,
		RequestTimeout:    defaultRequestTimeout,
		MaxAttempts:       defaultMaxAttempts,
	}
}

func (c Config) withDefaults() Config {
	if c.Region == "" {
		c.Region = defaultRegion
	}
	if c.PartSize == 0 {
		c.PartSize = defaultPartSize
	}
	if c.UploadConcurrency == 0 {
		c.UploadConcurrency = defaultUploadConcurrency
	}
	if c.RequestTimeout == 0 {
		c.RequestTimeout = defaultRequestTimeout
	}
	if c.MaxAttempts == 0 {
		c.MaxAttempts = defaultMaxAttempts
	}
	if c.PublicEndpoint == "" {
		c.PublicEndpoint = c.Endpoint
	}
	c.KeyPrefix = strings.TrimSuffix(c.KeyPrefix, "/")
	return c
}

// bucketName is the S3 naming rule that every provider accepts.
var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// regionName is a host label: the SDK refuses to sign for any other region.
var regionName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// validate reports every wrong setting. It never prints the secret.
func (c Config) validate() error {
	var errs []error
	fail := func(setting, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s %s", ErrInvalidConfig, setting, fmt.Sprintf(format, args...)))
	}
	if why := endpointProblem(c.Endpoint, c.Bucket); why != "" {
		fail("endpoint", "%s", why)
	}
	if why := endpointProblem(c.PublicEndpoint, c.Bucket); why != "" && c.PublicEndpoint != c.Endpoint {
		fail("public_endpoint", "%s", why)
	}
	if !bucketName.MatchString(c.Bucket) {
		fail("bucket", "%q is not a bucket name: use 3 to 63 lowercase letters, digits, dots and hyphens", c.Bucket)
	}
	if strings.HasSuffix(c.Bucket, "--x-s3") {
		fail("bucket", "is an S3 Express bucket, which signs its requests in another way")
	}
	if !regionName.MatchString(c.Region) {
		fail("region", "%q is not a region name such as us-east-1", c.Region)
	}
	for _, s := range []struct{ name, value string }{
		{"access_key_id", c.AccessKeyID},
		{"secret_access_key", c.SecretAccessKey.Reveal()},
	} {
		switch {
		case s.value == "":
			fail(s.name, "is empty")
		case strings.ContainsFunc(s.value, func(r rune) bool { return r <= ' ' || r > '~' }):
			fail(s.name, "holds a space, a line break or a character that is not ASCII")
		}
	}
	if c.KeyPrefix != "" {
		if why := keyProblem(c.KeyPrefix); why != "" {
			fail("key_prefix", "%s", why)
		}
	}
	if c.PartSize < minPartSize || c.PartSize > maxPartSize {
		fail("part_size", "is %d, want %d to %d bytes", c.PartSize, minPartSize, maxPartSize)
	}
	if c.UploadConcurrency < 1 || c.UploadConcurrency > maxUploads {
		fail("upload_concurrency", "is %d, want 1 to %d", c.UploadConcurrency, maxUploads)
	}
	if c.RequestTimeout < 0 {
		fail("request_timeout", "is negative")
	}
	if c.MaxAttempts < 1 || c.MaxAttempts > maxAttempts {
		fail("max_attempts", "is %d, want 1 to %d", c.MaxAttempts, maxAttempts)
	}
	return errors.Join(errs...)
}

// endpointProblem says why raw is not an endpoint, or returns "".
func endpointProblem(raw, bucket string) string {
	if raw == "" {
		return "is empty"
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return "is not a URL" // The error would print a password in the URL.
	case u.Scheme != "http" && u.Scheme != "https", u.Hostname() == "":
		return "must be a URL such as https://s3.example.com"
	case u.User != nil:
		return "holds a user name; the key goes in access_key_id and secret_access_key"
	case u.RawQuery != "" || u.Fragment != "":
		return "must not have a query or a fragment"
	case bucket != "" && path.Base(u.Path) == bucket:
		return "ends with the bucket; the bucket goes only in bucket"
	}
	return ""
}
