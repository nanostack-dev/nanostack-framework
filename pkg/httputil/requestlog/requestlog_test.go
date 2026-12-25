package requestlog_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/nanostack-dev/nanostack-framework/pkg/httputil/requestlog"
)

func TestMiddlewarePreservesBody(t *testing.T) {
	middleware := requestlog.New(zerolog.Nop(), requestlog.Options{LogRequestBody: true})
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if string(body) != "payload" {
			t.Fatalf("expected payload, got %q", string(body))
		}
		w.WriteHeader(http.StatusCreated)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("payload")))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", recorder.Code)
	}
}

// net/http keeps the first status, so the summary line reports that one.
func TestSummaryReportsTheStatusTheClientReceived(t *testing.T) {
	for name, first := range map[string]func(http.ResponseWriter){
		"after a write":  func(w http.ResponseWriter) { _, _ = w.Write([]byte("partial")) },
		"after a header": func(w http.ResponseWriter) { w.WriteHeader(http.StatusOK) },
		"after a flush":  func(w http.ResponseWriter) { _ = http.NewResponseController(w).Flush() },
		"after an informational header": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusOK)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			handler := requestlog.New(zerolog.New(&logs), requestlog.Options{})(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					first(w)
					w.WriteHeader(http.StatusInternalServerError)
				}))
			recorder := httptest.NewRecorder()

			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

			line := logs.String()
			if !strings.Contains(line, `"status":200`) || !strings.Contains(line, `"level":"info"`) {
				t.Fatalf("summary = %s, want status 200 at info level", line)
			}
		})
	}
}

// 101 is the final status of an upgraded connection, not an informational one.
func TestSummaryReportsSwitchingProtocols(t *testing.T) {
	var logs bytes.Buffer
	handler := requestlog.New(zerolog.New(&logs), requestlog.Options{})(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusSwitchingProtocols) }))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if line := logs.String(); !strings.Contains(line, `"status":101`) {
		t.Fatalf("summary = %s, want status 101", line)
	}
}
