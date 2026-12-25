package secret

import "testing"

// IsKey looks only in the bucket of the last byte, and finds each suffix there.
func TestIsKeyMatchesEverySuffix(t *testing.T) {
	t.Parallel()
	for _, suffix := range secretSuffixes {
		if !IsKey(suffix) {
			t.Errorf("IsKey(%q) = false", suffix)
		}
	}
}
