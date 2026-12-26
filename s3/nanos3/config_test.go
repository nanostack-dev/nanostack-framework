package nanos3_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/nanostack-framework/core/config/configtest"
	"github.com/nanostack-dev/nanostack-framework/core/secret"
	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

func TestDefaultConfigMatchesTheDefaultTags(t *testing.T) {
	configtest.AssertDefaults(t, nanos3.DefaultConfig())
}

// settings returns a valid Config for a store at endpoint.
func settings(endpoint string) nanos3.Config {
	cfg := nanos3.DefaultConfig()
	cfg.Endpoint = endpoint
	cfg.Bucket = "files"
	cfg.AccessKeyID = "key"
	cfg.SecretAccessKey = secret.New("hush-hush")
	return cfg
}

func TestAWrongSettingFailsTheStartBeforeAnyRequest(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*nanos3.Config)
		want   string
	}{
		"no endpoint":            {func(c *nanos3.Config) { c.Endpoint = "" }, "endpoint is empty"},
		"endpoint without http":  {func(c *nanos3.Config) { c.Endpoint = "s3.example.com" }, "endpoint must be a URL"},
		"endpoint with bucket":   {func(c *nanos3.Config) { c.Endpoint += "/files" }, "endpoint ends with the bucket"},
		"endpoint with a key":    {func(c *nanos3.Config) { c.Endpoint = "https://k:hush-hush@s3.example.com" }, "holds a user name"},
		"broken endpoint":        {func(c *nanos3.Config) { c.Endpoint = "https://k:hush-hush@s3 .example.com" }, "endpoint is not a URL"},
		"public endpoint query":  {func(c *nanos3.Config) { c.PublicEndpoint = "https://cdn.example.com?x=1" }, "public_endpoint must not have a query"},
		"no bucket":              {func(c *nanos3.Config) { c.Bucket = "" }, "bucket \"\" is not a bucket name"},
		"bucket with a path":     {func(c *nanos3.Config) { c.Bucket = "files/a" }, "is not a bucket name"},
		"wrong region":           {func(c *nanos3.Config) { c.Region = "us_east" }, `region "us_east" is not a region`},
		"express bucket":         {func(c *nanos3.Config) { c.Bucket = "a--usw2-az1--x-s3" }, "bucket is an S3 Express bucket"},
		"no access key":          {func(c *nanos3.Config) { c.AccessKeyID = "" }, "access_key_id is empty"},
		"no secret":              {func(c *nanos3.Config) { c.SecretAccessKey = secret.Secret{} }, "secret_access_key is empty"},
		"secret with a new line": {func(c *nanos3.Config) { c.SecretAccessKey = secret.New("hush-hush\n") }, "secret_access_key holds a space"},
		"prefix outside":         {func(c *nanos3.Config) { c.KeyPrefix = "../other" }, "key_prefix has a"},
		"prefix with a slash":    {func(c *nanos3.Config) { c.KeyPrefix = "/files" }, "key_prefix has an empty segment"},
		"small parts":            {func(c *nanos3.Config) { c.PartSize = 1 << 20 }, "part_size is 1048576"},
		"many uploads":           {func(c *nanos3.Config) { c.UploadConcurrency = 1000 }, "upload_concurrency is 1000"},
		"many attempts":          {func(c *nanos3.Config) { c.MaxAttempts = 100 }, "max_attempts is 100"},
		"negative timeout":       {func(c *nanos3.Config) { c.RequestTimeout = -time.Second }, "request_timeout is negative"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := settings("https://s3.invalid")
			tt.change(&cfg)
			_, err := nanos3.NewBucket(t.Context(), cfg, slog.Default(), nil)
			if !errors.Is(err, nanos3.ErrInvalidConfig) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("NewBucket = %v, want an ErrInvalidConfig with %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "hush") {
				t.Fatalf("the error prints the secret: %v", err)
			}
		})
	}
}

func TestEveryWrongSettingIsReportedAtOnce(t *testing.T) {
	_, err := nanos3.NewBucket(t.Context(), nanos3.Config{}, slog.Default(), nil)
	for _, setting := range []string{"endpoint", "bucket", "access_key_id", "secret_access_key"} {
		if err == nil || !strings.Contains(err.Error(), "config: "+setting+" ") {
			t.Errorf("NewBucket = %v, want %s in it", err, setting)
		}
	}
}
