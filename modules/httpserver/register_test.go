package httpserver

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"

	"go.uber.org/fx/fxtest"
)

func TestStartFailsWhenThePortIsTaken(t *testing.T) {
	taken, err := new(net.ListenConfig).Listen(t.Context(), "tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	lifecycle := fxtest.NewLifecycle(t)
	Register(Params{Lifecycle: lifecycle}, Options{Port: portOf(t, taken)})

	err = lifecycle.Start(t.Context())

	if err == nil || !strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("Start = %v, want the bind error", err)
	}
}

func TestStartServesUntilStop(t *testing.T) {
	free, err := new(net.ListenConfig).Listen(t.Context(), "tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	options := Options{
		Port:    portOf(t, free),
		OpenAPI: []byte("openapi: 3.0.3\ninfo: {title: t, version: '1'}\npaths: {}\n"),
	}
	if err = free.Close(); err != nil {
		t.Fatal(err)
	}
	lifecycle := fxtest.NewLifecycle(t)
	Register(Params{Lifecycle: lifecycle}, options)
	if err = lifecycle.Start(t.Context()); err != nil {
		t.Fatal(err)
	}

	// The port is bound when Start returns, so the first request connects.
	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodGet,
		"http://"+free.Addr().String()+"/openapi.yaml",
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if err = lifecycle.Stop(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
}

func portOf(t *testing.T, listener net.Listener) int {
	t.Helper()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address is %T", listener.Addr())
	}
	return addr.Port
}
