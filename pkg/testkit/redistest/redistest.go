// Package redistest gives tests a real Redis or Valkey server.
//
// The server starts on first use and is shared by every test of the test
// binary: a package that never asks for it starts nothing. Each test gets its
// own key namespace, emptied when the test ends, so tests can run in parallel
// against the one server.
//
// Set REDIS_TEST_ADDR to use a server you run yourself. Otherwise the package
// starts a container (REDIS_TEST_IMAGE, default DefaultImage) through
// testcontainers, which removes it when the test binary exits.
//
// For failure tests, StartServer gives a test a server of its own to restart,
// pause or disconnect, and FaultyClient gives a client that loses replies.
package redistest

import (
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/nanostack-dev/nanostack-framework/internal/redistest"
	"github.com/nanostack-dev/nanostack-framework/pkg/redisx"
)

// DefaultImage is the server image started when REDIS_TEST_IMAGE is empty.
const DefaultImage = redistest.DefaultImage

// Addr returns the address of the shared server, and starts it on first use.
// The test fails when the server cannot start.
func Addr(t testing.TB) string {
	t.Helper()
	return redistest.Addr(t)
}

// Client returns a go-redis client to the shared server, closed when the test
// ends.
func Client(t testing.TB) *redis.Client {
	t.Helper()
	return redistest.Client(t)
}

// Namespace returns a key prefix unique to the test. When the test ends, every
// key that contains it is deleted, including the hash-tagged keys of a
// redisx.Mutex.
func Namespace(t testing.TB) string {
	t.Helper()
	return redistest.Namespace(t)
}

// New returns a redisx.Client on the shared server, under a Namespace of its
// own.
func New(t testing.TB) *redisx.Client {
	t.Helper()
	return redisx.New(Client(t), redisx.WithPrefix(Namespace(t)))
}
