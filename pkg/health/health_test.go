package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

func TestHandler(t *testing.T) {
	recorder := httptest.NewRecorder()
	NewHandler(
		Config{Service: "svc", Version: "v1", CommitSHA: "abc"},
	).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", recorder.Code)
	}
	var payload map[string]any
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload["service"] != "svc" {
		t.Fatalf("unexpected service: %+v", payload)
	}
}

func TestDynamicRegistry(t *testing.T) {
	t.Run("Healthy Checks", func(t *testing.T) {
		reg := NewRegistry()
		reg.Register(NewChecker("db", func(context.Context) error {
			return nil
		}))
		reg.Register(NewChecker("redis", func(context.Context) error {
			return nil
		}))

		recorder := httptest.NewRecorder()
		handler := NewHandler(Config{
			Service:  "svc",
			Registry: reg,
		})
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))

		if recorder.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", recorder.Code)
		}

		var payload map[string]any
		if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
			t.Fatalf("decode response: %v", err)
		}

		if payload["db"] != "HEALTHY" || payload["redis"] != "HEALTHY" || payload["status"] != "HEALTHY" {
			t.Fatalf("expected healthy checks, got: %+v", payload)
		}
	})

	t.Run("Unhealthy Check", func(t *testing.T) {
		reg := NewRegistry()
		reg.Register(NewChecker("db", func(context.Context) error {
			return nil
		}))
		reg.Register(NewChecker("redis", func(context.Context) error {
			return errors.New("connection pool exhausted")
		}))

		recorder := httptest.NewRecorder()
		handler := NewHandler(Config{
			Service:  "svc",
			Registry: reg,
		})
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))

		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", recorder.Code)
		}

		var payload map[string]any
		if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
			t.Fatalf("decode response: %v", err)
		}

		if payload["db"] != "HEALTHY" || payload["redis"] != "UNHEALTHY: connection pool exhausted" ||
			payload["status"] != "UNHEALTHY" {
			t.Fatalf("expected unhealthy status, got: %+v", payload)
		}
	})
}

// A checker that ignores its context is reported after the timeout, and the
// other results are kept.
func TestEvaluateDoesNotWaitForACheckerThatIgnoresItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		reg := NewRegistry()
		reg.Register(NewChecker("db", func(context.Context) error { <-release; return nil }))
		reg.Register(NewChecker("redis", func(context.Context) error { return nil }))
		began := time.Now()

		results, healthy := reg.Evaluate(t.Context())

		if took := time.Since(began); took != checkTimeout {
			t.Fatalf("Evaluate took %s, want %s", took, checkTimeout)
		}
		if healthy || results["db"] != "UNHEALTHY: context deadline exceeded" || results["redis"] != "HEALTHY" {
			t.Fatalf("Evaluate = %v, healthy %v", results, healthy)
		}
	})
}
