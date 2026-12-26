package s3test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

// Server is a store of its own for one test, for tests that break it. It
// always runs in a container, which is removed when the test ends.
type Server struct {
	container testcontainers.Container
	cfg       nanos3.Config
}

// StartServer starts a Server for t. It needs Docker: without it the test is
// skipped when S3_TEST_ENDPOINT is set, and fails otherwise.
func StartServer(t testing.TB) *Server {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	container, err := testcontainers.GenericContainer(ctx, request())
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		if os.Getenv("S3_TEST_ENDPOINT") != "" {
			t.Skipf("s3test: StartServer needs Docker: %v", err)
		}
		t.Fatalf("s3test: start %s (is Docker running?): %v", image(), err)
	}
	endpoint, err := container.PortEndpoint(ctx, port, "http")
	if err != nil {
		t.Fatalf("s3test: read the address of %s: %v", image(), err)
	}
	return &Server{container: container, cfg: containerConfig(endpoint)}
}

// Config returns the configuration of the server.
func (s *Server) Config() nanos3.Config { return s.cfg }

// Stop stops the server for good: connections are refused.
func (s *Server) Stop(t testing.TB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	timeout := time.Duration(0)
	if err := s.container.Stop(ctx, &timeout); err != nil {
		t.Fatalf("s3test: stop the server: %v", err)
	}
}

// Pause freezes the server: connections stay open and nothing answers. The
// server resumes when the test ends if you do not call Resume.
func (s *Server) Pause(t testing.TB) {
	t.Helper()
	if err := s.docker(func(ctx context.Context, docker *testcontainers.DockerClient, id string) error {
		_, err := docker.ContainerPause(ctx, id, client.ContainerPauseOptions{})
		return err
	}); err != nil {
		t.Fatalf("s3test: pause the server: %v", err)
	}
	t.Cleanup(func() { _ = s.resume() }) // CleanupContainer removes it next.
}

// Resume undoes Pause. The server then answers the requests that waited.
func (s *Server) Resume(t testing.TB) {
	t.Helper()
	if err := s.resume(); err != nil {
		t.Fatalf("s3test: resume the server: %v", err)
	}
}

func (s *Server) resume() error {
	return s.docker(func(ctx context.Context, docker *testcontainers.DockerClient, id string) error {
		state, err := s.container.State(ctx)
		if err != nil || !state.Paused {
			return err
		}
		_, err = docker.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{})
		return err
	})
}

func (s *Server) docker(call func(context.Context, *testcontainers.DockerClient, string) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	docker, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		return err
	}
	defer docker.Close()
	return call(ctx, docker, s.container.GetContainerID())
}
