package app

import (
	"testing"

	"go.uber.org/fx"
)

func TestBuilderOptionsAreCopied(t *testing.T) {
	builder := New("svc").With(fx.NopLogger)
	builder.Options()[0] = nil
	if got := builder.Options(); len(got) != 1 || got[0] == nil {
		t.Fatalf("Options() = %v, want the builder's option kept", got)
	}
}

func TestEmptyBuilder(t *testing.T) {
	builder := New("svc")
	if options := builder.Options(); options != nil {
		t.Fatal("expected nil options before configuration")
	}
	if builder.ServiceName() != "svc" {
		t.Fatalf("unexpected service name %q", builder.ServiceName())
	}
}
