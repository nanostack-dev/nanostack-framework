package nanos3_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

func TestASpanHasNoKeyAndNeedsAParent(t *testing.T) {
	f := newFake(t, func(n int, w http.ResponseWriter, _ *http.Request) {
		if n > 1 {
			fail(w, http.StatusForbidden, "AccessDenied")
		}
	})
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	b, err := nanos3.NewBucket(t.Context(), settings(f.URL), slog.New(slog.DiscardHandler), tp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.Head(t.Context(), "org-secret/file"); err != nil {
		t.Fatal(err)
	}
	if n := len(recorder.Ended()); n != 0 {
		t.Fatalf("%d spans without a parent", n)
	}
	ctx, parent := tp.Tracer("test").Start(t.Context(), "parent")
	_, err = b.Get(ctx, "org-secret/file")
	parent.End()
	spans := recorder.Ended()
	if err == nil || len(spans) != 2 || spans[0].Name() != "s3.get" || spans[0].Status().Code != codes.Error {
		t.Fatalf("spans = %v after %v, want a failed s3.get and its parent", spans, err)
	}
	if text := fmt.Sprint(
		spans[0].Attributes(),
		spans[0].Status(),
		spans[0].Events(),
	); strings.Contains(
		text,
		"org-secret",
	) ||
		!strings.Contains(text, "AccessDenied") {
		t.Fatalf("the span says %s", text)
	}
}
