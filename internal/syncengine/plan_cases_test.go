package syncengine

import (
	"context"
	"testing"
	"time"
)

// These tests map directly to the boundary cases plan-razrabotki.md section
// 7 resolves, verified end-to-end through the real Engine rather than just
// at the queue-package unit level.

func TestPlanCase_ColdStart_AlreadyMatchingActual_IsNotResent(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	fw.setActual(100, 10) // WB already has what the CSV wants, from a previous run

	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := e.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	puts, _, _ := fw.counts()
	if puts != 0 {
		t.Fatalf("puts = %d, want 0: an item already in sync at cold start must not be resent (plan 7.4)", puts)
	}
	if c := e.q.Counts(); c.Priority2 != 1 {
		t.Fatalf("got %+v, want priority2=1 immediately", c)
	}
}

func TestPlanCase_ChronicRetryableError_DoesNotStarveOtherItems(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"bad"}},
		{nmID: 2, chrtID: 200, skus: []string{"good"}},
	}
	fw.putStatusFor[100] = 500 // "bad" never succeeds

	e, _ := buildEngine(t, fw, "баркод;остаток\nbad;10\ngood;20\n")
	e.cfg.MaxInFlightCeiling = 4

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)
	e.tick(ctx)

	deadline := time.Now().Add(2 * time.Second)
	goodSynced := false
	for time.Now().Before(deadline) && !goodSynced {
		for i := 0; i < 4; i++ {
			dctx, dcancel := context.WithTimeout(ctx, 50*time.Millisecond)
			e.dispatchOne(dctx)
			dcancel()
		}
		for _, it := range e.q.Snapshot() {
			if it.Barcode == "good" && it.Priority == 2 {
				goodSynced = true
			}
		}
	}
	if !goodSynced {
		t.Fatal("'good' never reached priority 2: it was starved by the chronically failing 'bad' item")
	}
}

func TestPlanCase_BusinessError_DoesNotBurnBudgetEveryTick(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	fw.putStatus = 422

	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)

	e.tick(ctx)
	e.dispatchOne(ctx) // first and only legitimate attempt; gets 422 -> attention

	puts1, _, _ := fw.counts()
	if puts1 != 1 {
		t.Fatalf("puts = %d, want exactly 1 after the first attempt", puts1)
	}

	// Several more ticks with the SAME required quantity must not retry it.
	for i := 0; i < 5; i++ {
		e.tick(ctx)
	}
	puts2, _, _ := fw.counts()
	if puts2 != 1 {
		t.Fatalf("puts = %d after 5 more ticks, want still 1 (attention item must not retry until desired changes)", puts2)
	}

	snap := e.q.Snapshot()
	if len(snap) != 1 || !snap[0].Attention {
		t.Fatalf("got %+v, want attention", snap)
	}
}
