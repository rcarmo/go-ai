package goai_test

import (
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Official v1.10.0 packages/ai/package.json and src/utils/version.ts.
// Native platform fields remain Go-specific.
func TestOfficial1100DefaultIdentityVersion(t *testing.T) {
	if got := goai.GetClientVersion(nil); got != "1.10.0" {
		t.Errorf("default release version=%q want 1.10.0", got)
	}
	if got := goai.FormatUserAgent(nil); !strings.HasPrefix(got, "pi/1.10.0 (") {
		t.Errorf("default user agent=%q", got)
	}
	version := "app-version"
	if got := goai.GetClientVersion(&goai.ClientIdentity{Version: &version}); got != version {
		t.Errorf("custom version=%q", got)
	}
}
