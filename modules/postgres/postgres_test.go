package postgres

import (
	"context"
	"testing"

	"github.com/XSAM/otelsql"
	"github.com/lib/pq"
	"go.opentelemetry.io/otel/trace"
)

func TestQueriesTraceOnlyInsideAnExistingTrace(t *testing.T) {
	if hasParentSpan(context.Background(), otelsql.MethodConnQuery, "select 1", nil) {
		t.Fatal("a query without a parent span must not start a trace")
	}
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled,
	}))
	if !hasParentSpan(ctx, otelsql.MethodConnQuery, "select 1", nil) {
		t.Fatal("a query inside a trace must produce a child span")
	}
}

func TestDSNKeepsEveryValue(t *testing.T) {
	cfg := Config{
		Host: "db.internal", Port: 5432, User: "app user", Password: `it's a "pass" \ word`,
		DBName: "billing", SSLMode: "disable",
	}

	got, err := pq.NewConfig(cfg.DSN())

	if err != nil {
		t.Fatalf("lib/pq rejects the DSN: %v", err)
	}
	if got.Host != cfg.Host || got.User != cfg.User || got.Password != cfg.Password || got.Database != cfg.DBName {
		t.Fatalf("lib/pq reads host %q user %q password %q database %q, want %+v",
			got.Host, got.User, got.Password, got.Database, cfg)
	}
}

func TestDSNWithAnEmptyPasswordKeepsTheDatabase(t *testing.T) {
	got, err := pq.NewConfig(Config{Host: "h", Port: 1, User: "u", DBName: "billing", SSLMode: "disable"}.DSN())
	if err != nil {
		t.Fatal(err)
	}
	if got.Password != "" || got.Database != "billing" {
		t.Fatalf("lib/pq reads password %q database %q", got.Password, got.Database)
	}
}
