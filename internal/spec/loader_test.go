package spec

import (
	"testing"
	"time"
)

// Asserts N calls cost close to one parse rather than N. The multiplier is
// generous enough for machine noise but still catches a caching regression.
func TestLoad_IsMemoizedAcrossCalls(t *testing.T) {
	// Warm any one-time global costs (e.g. the loader's internal setup) so the
	// timed portion isolates the cost of Load itself.
	if _, err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	start := time.Now()
	if _, err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	single := time.Since(start)

	const n = 20
	start = time.Now()
	for i := 0; i < n; i++ {
		if _, err := Load(); err != nil {
			t.Fatalf("Load: %v", err)
		}
	}
	total := time.Since(start)

	// 5x of a single call comfortably separates "cached" from "re-parsed 20
	// times" while tolerating scheduling noise.
	budget := single * 5
	if budget < time.Millisecond {
		budget = time.Millisecond
	}
	if total > budget {
		t.Errorf("%d calls to Load took %v (one call took %v); want caching to keep total near a single parse (budget %v)", n, total, single, budget)
	}
}

func TestLoad_ParsesEmbeddedSpec(t *testing.T) {
	doc, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if doc.Info == nil || doc.Info.Title == "" {
		t.Fatal("spec has no Info.Title")
	}
}

func TestRegions_ComeFromServers(t *testing.T) {
	doc, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	regions := Regions(doc)
	if len(regions) < 2 {
		t.Fatalf("Regions returned %d entries, want at least 2", len(regions))
	}

	byKey := map[string]Region{}
	for _, r := range regions {
		byKey[r.Key] = r
	}
	us, ok := byKey["us"]
	if !ok {
		t.Fatalf("no region keyed \"us\"; got %v", byKey)
	}
	if us.BaseURL != "https://us.api.flexprice.io/v1" {
		t.Errorf("us BaseURL = %q", us.BaseURL)
	}
	if _, ok := byKey["in"]; !ok {
		t.Errorf("no region keyed \"in\"; got %v", byKey)
	}
}

// Webhook documentation stubs have synthetic paths that 404 if called. They
// must never become commands. Design doc §5.
func TestOperations_ExcludeWebhookEventStubs(t *testing.T) {
	doc, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, op := range Operations(doc) {
		if op.Tag == WebhookEventsTag {
			t.Fatalf("operation %s is tagged %q and must be excluded", op.ID, WebhookEventsTag)
		}
		if op.ID == "" {
			t.Fatalf("operation at %s %s has no operationId", op.Method, op.Path)
		}
	}
}
