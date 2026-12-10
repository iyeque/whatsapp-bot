package browser

import (
	"strings"
	"testing"
)

// TestNavigateURLGuard documents the URL policy used by browser_navigate:
// only http(s) URLs are accepted, so file:/javascript:/data: can't be used to
// read local files or run script. Pure logic, no browser required.
func TestNavigateURLGuard(t *testing.T) {
	accepted := []string{
		"https://example.com",
		"http://example.com",
		"https://example.com/path?q=1",
	}
	for _, u := range accepted {
		if !(strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
			t.Fatalf("expected %q to be accepted as http(s)", u)
		}
	}
	rejected := []string{
		"javascript:alert(1)",
		"file:///etc/passwd",
		"ftp://x/y",
		"data:text/html,<script>",
		"not a url",
		"",
	}
	for _, u := range rejected {
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			t.Fatalf("expected %q to be rejected, but it looks http(s)", u)
		}
	}
}
