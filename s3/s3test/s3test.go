// Package s3test gives tests a real S3 store.
//
// The store starts on first use and is shared by every test of the test
// binary. Each test gets its own key prefix, emptied when the test ends, so
// tests can run in parallel in the one bucket.
//
// The package starts a versitygw container (S3_TEST_IMAGE, default
// DefaultImage) through testcontainers, which removes it when the test binary
// exits. It accepts browser requests from every origin.
//
// Set S3_TEST_ENDPOINT to use another store, such as a bucket of a real
// provider: then S3_TEST_BUCKET, S3_TEST_ACCESS_KEY_ID and
// S3_TEST_SECRET_ACCESS_KEY are required, and S3_TEST_REGION and
// S3_TEST_PATH_STYLE are optional.
package s3test

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/nanostack-dev/nanostack-framework/core/secret"
	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

const (
	// DefaultImage is the store started when S3_TEST_IMAGE is empty.
	DefaultImage = "versity/versitygw:v1.12.0"

	bucket       = "test"
	accessKey    = "test"
	secretKey    = "test-secret"
	port         = "7070/tcp"
	startTimeout = 2 * time.Minute
)

//nolint:gochecknoglobals // One store per test binary is the point of the package.
var shared = sync.OnceValues(start)

// Config returns the configuration of the shared store, with a KeyPrefix of
// its own. When the test ends, every object under the prefix is deleted. The
// test fails when the store cannot start.
func Config(t testing.TB) nanos3.Config {
	t.Helper()
	cfg, err := shared()
	if err != nil {
		t.Fatalf("s3test: %v", err)
	}
	cfg.KeyPrefix = "test-" + strings.ToLower(rand.Text()[:12])
	t.Cleanup(func() {
		if emptyErr := empty(cfg); emptyErr != nil {
			t.Errorf("s3test: empty %s: %v", cfg.KeyPrefix, emptyErr)
		}
	})
	return cfg
}

// Bucket returns a bucket of the shared store, under a Config of its own.
func Bucket(t testing.TB) *nanos3.Bucket {
	t.Helper()
	return Open(t, Config(t))
}

// Open returns the bucket of cfg, stopped when the test ends.
func Open(t testing.TB, cfg nanos3.Config) *nanos3.Bucket {
	t.Helper()
	b, err := nanos3.NewBucket(t.Context(), cfg, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatalf("s3test: %v", err)
	}
	t.Cleanup(func() { _ = b.Stop(context.Background()) })
	return b
}

func empty(cfg nanos3.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	b, err := nanos3.NewBucket(ctx, cfg, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		return err
	}
	defer func() { _ = b.Stop(ctx) }()
	var keys []string
	for object, listErr := range b.All(ctx, "") {
		if listErr != nil {
			return listErr
		}
		keys = append(keys, object.Key)
	}
	return b.DeleteMany(ctx, keys)
}

func start() (nanos3.Config, error) {
	if endpoint := os.Getenv("S3_TEST_ENDPOINT"); endpoint != "" {
		return fromEnv(endpoint)
	}
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	container, err := testcontainers.GenericContainer(ctx, request())
	if err != nil {
		return nanos3.Config{}, fmt.Errorf(
			"start %s (is Docker running? set S3_TEST_ENDPOINT to use another store): %w", image(), err)
	}
	endpoint, err := container.PortEndpoint(ctx, port, "http")
	if err != nil {
		return nanos3.Config{}, fmt.Errorf("read the address of %s: %w", image(), err)
	}
	return containerConfig(endpoint), nil
}

func fromEnv(endpoint string) (nanos3.Config, error) {
	cfg := nanos3.DefaultConfig()
	cfg.Endpoint = endpoint
	cfg.Bucket = os.Getenv("S3_TEST_BUCKET")
	cfg.AccessKeyID = os.Getenv("S3_TEST_ACCESS_KEY_ID")
	cfg.SecretAccessKey = secret.New(os.Getenv("S3_TEST_SECRET_ACCESS_KEY"))
	cfg.Region = cmp.Or(os.Getenv("S3_TEST_REGION"), cfg.Region)
	if style := os.Getenv("S3_TEST_PATH_STYLE"); style != "" {
		on, err := strconv.ParseBool(style)
		if err != nil {
			return cfg, errors.New("S3_TEST_PATH_STYLE is not a boolean")
		}
		cfg.PathStyle = on
	}
	return cfg, nil
}

// request describes the container. versitygw keeps a bucket as a directory, so
// making the directory makes the bucket.
func request() testcontainers.GenericContainerRequest {
	return testcontainers.GenericContainerRequest{
		Image:        image(),
		ExposedPorts: []string{port},
		Env:          map[string]string{"ROOT_ACCESS_KEY": accessKey, "ROOT_SECRET_KEY": secretKey},
		Entrypoint:   []string{"sh", "-c"},
		Cmd: []string{
			"mkdir -p /data/" + bucket + " && exec versitygw --cors-allow-origin '*' --health /health posix /data",
		},
		WaitingFor: wait.ForHTTP("/health").WithPort(port),
		Started:    true,
	}
}

func containerConfig(endpoint string) nanos3.Config {
	cfg := nanos3.DefaultConfig()
	cfg.Endpoint = endpoint
	cfg.Bucket = bucket
	cfg.AccessKeyID = accessKey
	cfg.SecretAccessKey = secret.New(secretKey)
	return cfg
}

func image() string { return cmp.Or(os.Getenv("S3_TEST_IMAGE"), DefaultImage) }
