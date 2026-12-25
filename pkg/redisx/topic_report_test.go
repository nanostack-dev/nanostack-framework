package redisx

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/nanostack-dev/nanostack-framework/pkg/log"
)

// A subscriber without OnError on a context without a logger still gets its
// line, from the installed base logger.
func TestFailureWithoutOnErrorIsLoggedWithoutAContextLogger(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Install(log.NewBinder(zerolog.New(&logs)))
	t.Cleanup(func() { log.Install(previous) })

	Topic[string]{channel: "app:events"}.report(context.Background(), errors.New("refused"))

	if line := logs.String(); !strings.Contains(line, `"level":"error"`) || !strings.Contains(line, "refused") {
		t.Fatalf("log = %q, want the failure at error level", line)
	}
}
