package syncengine

import (
	"context"
	"testing"

	"wbstocks/internal/wbclient"
)

// brokenClientFor builds a client identical to e's, except the named API
// group ("content", "marketplace", or "common") points at a server that
// answers everything with 401.
func brokenClientFor(t *testing.T, e *Engine, which string) *wbclient.Client {
	t.Helper()
	broken := brokenAuthServer(t)
	cfg := wbclient.Config{
		Token:              e.cfg.WBToken,
		ContentAPIBase:     e.cfg.ContentAPIBase,
		MarketplaceAPIBase: e.cfg.MarketplaceAPIBase,
		CommonAPIBase:      e.cfg.CommonAPIBase,
	}
	switch which {
	case "content":
		cfg.ContentAPIBase = broken
	case "marketplace":
		cfg.MarketplaceAPIBase = broken
	case "common":
		cfg.CommonAPIBase = broken
	}
	return wbclient.New(cfg)
}

func TestSelfCheck_AllHealthy(t *testing.T) {
	fw := newFakeWB()
	fw.warehouses = []whFixture{{id: 1, name: "A"}}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;5\n")

	results := e.SelfCheck(context.Background())
	if len(results) < 4 {
		t.Fatalf("expected at least 4 checks (3 pings + warehouses), got %d: %+v", len(results), results)
	}
	for _, r := range results {
		if !r.OK {
			t.Errorf("check %q failed unexpectedly: %+v", r.Name, r)
		}
	}
}

func TestSelfCheck_ReportsEachAddressIndependently(t *testing.T) {
	fw := newFakeWB()
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;5\n")
	// Break only the common-api address.
	e.client = brokenClientFor(t, e, "common")

	results := e.SelfCheck(context.Background())
	var sawFailure bool
	for _, r := range results {
		if r.Name == "common-api" && !r.OK {
			sawFailure = true
		}
	}
	if !sawFailure {
		t.Fatalf("expected common-api check to fail, got %+v", results)
	}
}
