package ai

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSelectProviderWorkersAI(t *testing.T) {
	t.Setenv("AI_PROVIDER", "WORKERSAI")
	t.Setenv("WORKERSAI_ACCOUNT_ID", "acct")
	t.Setenv("WORKERSAI_API_TOKEN", "tok")
	p := selectProvider()
	if p == nil {
		t.Fatal("expected a provider")
	}
	if p.Name() != "workersai" {
		t.Fatalf("expected workersai, got %q", p.Name())
	}
}

func TestSelectProviderWorkersAI_NotDefaultWithoutCreds(t *testing.T) {
	// Without AI_PROVIDER, Workers AI should not be auto-selected (avoid calling
	// with missing creds). Ensure default path doesn't pick workersai.
	t.Setenv("AI_PROVIDER", "")
	t.Setenv("WORKERSAI_ACCOUNT_ID", "")
	t.Setenv("WORKERSAI_API_TOKEN", "")
	if p := selectProvider(); p != nil && strings.Contains(p.Name(), "workers") {
		t.Fatalf("workersai should not be selected without credentials/override, got %q", p.Name())
	}
}

func TestWorkersAIRouteModel_VisionAndBig(t *testing.T) {
	t.Setenv("WORKERSAI_VISION_MODEL", "")
	t.Setenv("WORKERSAI_BIG_MODEL", "")
	t.Setenv("WORKERSAI_MODEL", "")
	// image -> vision model
	if got := workersAIRouteModel("describe", []byte("x"), "image/jpeg"); got != "@cf/meta/llama-3.2-11b-vision-instruct" {
		t.Fatalf("vision route: got %q", got)
	}
	// long text -> big model
	long := strings.Repeat("word ", 1200)
	if got := workersAIRouteModel(long, nil, "text/plain"); got != "@cf/meta/llama-3.3-70b-instruct-fp8-fast" {
		t.Fatalf("big route: got %q", got)
	}
	// short text -> default
	if got := workersAIRouteModel("hi", nil, "text/plain"); got != "@cf/google/gemma-4-26b-a4b-it" {
		t.Fatalf("default route: got %q", got)
	}
}

func TestGenerateImage_NoCredsFailsCleanly(t *testing.T) {
	t.Setenv("WORKERSAI_ACCOUNT_ID", "")
	t.Setenv("WORKERSAI_API_TOKEN", "")
	_, _, err := GenerateImage(context.Background(), "a cat", 2*time.Second)
	if err == nil {
		t.Fatal("expected error without credentials")
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("expected credential error, got: %v", err)
	}
}

func TestTextProviders_WorkersAIAsFallbackOnLocalPrimary(t *testing.T) {
	// wb1 local-primary mode: AI_PROVIDER=LOCAL, Workers AI creds present.
	t.Setenv("AI_PROVIDER", "LOCAL")
	t.Setenv("WORKERSAI_ACCOUNT_ID", "acct")
	t.Setenv("WORKERSAI_API_TOKEN", "tok")
	ps := textProviders()
	// first should be local; workersai should appear later as fallback
	if len(ps) == 0 || ps[0].Name() != "local" {
		t.Fatalf("expected local primary, got first=%v", ps)
	}
	found := false
	for _, p := range ps {
		if p.Name() == "workersai" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected workersai in fallback list when creds present")
	}
}

func TestTextProviders_WorkersAIPrimaryOnCloud(t *testing.T) {
	// cloud-hosted mode: AI_PROVIDER=WORKERSAI -> primary, not duplicated.
	t.Setenv("AI_PROVIDER", "WORKERSAI")
	t.Setenv("WORKERSAI_ACCOUNT_ID", "acct")
	t.Setenv("WORKERSAI_API_TOKEN", "tok")
	ps := textProviders()
	if len(ps) == 0 || ps[0].Name() != "workersai" {
		t.Fatalf("expected workersai primary, got first=%v", ps)
	}
	// must not appear twice
	count := 0
	for _, p := range ps {
		if p.Name() == "workersai" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("workersai should appear once, got %d", count)
	}
}
