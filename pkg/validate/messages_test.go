package validate

import (
	"strings"
	"testing"
)

// The path the request_url message recommends is one the rule accepts.
func TestRequestURLMessageRecommendsAnAcceptedValue(t *testing.T) {
	sv, err := NewStructValidator()
	if err != nil {
		t.Fatal(err)
	}
	apierr := sv.Validate(struct {
		URL string `json:"url" validate:"request_url"`
	}{URL: "nope"})
	if apierr == nil {
		t.Fatal("expected a validation error")
	}
	_, example, found := strings.Cut(
		apierr.Details[0].Message,
		"url must be a valid URL or use a template variable like ",
	)
	if !found || !IsRequestURL(example) {
		t.Fatalf("message %q recommends %q, which request_url refuses", apierr.Details[0].Message, example)
	}
}
