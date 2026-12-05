package syncengine

import (
	"context"
	"testing"
	"time"

	"wbstocks/internal/config"
	"wbstocks/internal/queue"
	"wbstocks/internal/ratecontrol"
	"wbstocks/internal/state"
)

func TestRunOnce_DrainsAllMismatchedItems(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"111"}},
		{nmID: 2, chrtID: 200, skus: []string{"222"}},
		{nmID: 3, chrtID: 300, skus: []string{"333"}},
	}
	// All start at 0 actual, CSV wants nonzero -> all need sending.
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n222;20\n333;30\n")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	counts := e.q.Counts()
	if counts.Priority1 != 0 || counts.Priority2 != 3 {
		t.Fatalf("got %+v, want everything drained to priority 2", counts)
	}
	puts, _, _ := fw.counts()
	if puts != 3 {
		t.Fatalf("puts = %d, want 3 (one PUT per item, per-item mode)", puts)
	}

	// The persisted state file (what -once / the "Проверка" step leaves
	// behind for the status page to read after a restart) must reflect
	// the post-drain outcome, not just the pre-dispatch tick snapshot.
	snap, err := state.Load(e.cfg.StateFilePath)
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	if snap.Counts.Priority2 != 3 || snap.Counts.Priority1 != 0 {
		t.Fatalf("persisted state after RunOnce = %+v, want the final drained counts", snap.Counts)
	}
}

func TestRun_EndToEnd_SingleItemMode_EventuallySyncsEverything(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"111"}},
		{nmID: 2, chrtID: 200, skus: []string{"222"}},
	}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n222;20\n")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)

	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		c := e.q.Counts()
		if c.Priority2 == 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done

	c := e.q.Counts()
	if c.Priority2 != 2 {
		t.Fatalf("got %+v, want both items synced", c)
	}
}

func TestHalt_StopsNewDispatchButLeavesQueueConsistent(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	fw.putStatus = 401 // every PUT is a fatal auth failure
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)

	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if halted, _ := e.Halted(); halted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	halted, reason := e.Halted()
	if !halted {
		t.Fatal("expected engine to halt after a 401 from PUT")
	}
	if reason == "" {
		t.Error("expected non-empty halt reason")
	}

	putsBefore, _, _ := fw.counts()
	time.Sleep(200 * time.Millisecond)
	putsAfter, _, _ := fw.counts()
	cancel()
	<-done

	// A handful of in-flight requests may still land right at the moment
	// of halting, but it must not keep hammering the (already known bad)
	// endpoint indefinitely.
	if putsAfter-putsBefore > 3 {
		t.Fatalf("PUT count kept growing after halt: before=%d after=%d", putsBefore, putsAfter)
	}
}

func TestAdaptiveConcurrency_BacksOffOn429ThenRecovers(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}

	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	e.cfg.MaxInFlightCeiling = 16
	e.cfg.StartInFlight = 8
	// A short default cooldown keeps the test fast while still exercising
	// several throttle cycles inside its time budget.
	e.rate = ratecontrol.New(ratecontrol.Config{Start: 8, Min: 1, Max: 16, GrowEvery: 3, DefaultCooldown: 5 * time.Millisecond})

	ctx := context.Background()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)
	e.tick(ctx) // populate the queue: "111" (desired 10, actual 0) -> priority 1

	limitBefore := e.rate.Limit()

	// Force every PUT to look throttled for a little while.
	fw.putStatus = 429
	fw.putRetryAfterSeconds = 0

	runCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	for runCtx.Err() == nil {
		e.dispatchOne(runCtx)
	}
	cancel()

	limitAfterThrottle := e.rate.Limit()
	if limitAfterThrottle >= limitBefore {
		t.Fatalf("expected the concurrency limit to drop under sustained 429s: before=%d after=%d", limitBefore, limitAfterThrottle)
	}

	// Now WB behaves; the controller should climb back up as PUTs succeed.
	fw.putStatus = 200
	// Need the item mismatched again each round so there's always work;
	// flip desired CSV value won't matter since queue item stays at
	// priority 1 until a successful PUT — but a successful PUT sets
	// Actual=Desired and moves to priority 2, stopping new dispatch. To
	// observe sustained growth we keep resetting the mismatch between
	// rounds using Reconcile directly against the queue.
	grew := false
	for i := 0; i < 50; i++ {
		e.q.Reconcile(time.Now(), map[string]int64{"111": int64(10 + i)}, map[string]int64{"111": 0}, map[string]int64{"111": 100})
		rctx, rcancel := context.WithTimeout(ctx, 30*time.Millisecond)
		for rctx.Err() == nil {
			e.dispatchOne(rctx)
		}
		rcancel()
		if e.rate.Limit() > limitAfterThrottle {
			grew = true
			break
		}
	}
	if !grew {
		t.Fatalf("expected the concurrency limit to recover after WB stopped throttling: stuck at %d", e.rate.Limit())
	}
}

func TestBatchMode_VerifiesEachItemAfterOneBatchPUT(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"111"}},
		{nmID: 2, chrtID: 200, skus: []string{"222"}},
	}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n222;20\n")
	if err := e.SetSyncMode(config.SyncModeBatch); err != nil {
		t.Fatalf("SetSyncMode: %v", err)
	}

	ctx := context.Background()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)
	e.tick(ctx)

	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		c := e.q.Counts()
		if c.Priority2 == 2 || runCtx.Err() != nil {
			break
		}
		e.dispatchOne(runCtx)
	}

	c := e.q.Counts()
	if c.Priority2 != 2 {
		t.Fatalf("got %+v, want both items verified+synced via batch mode", c)
	}
	puts, gets, _ := fw.counts()
	if puts == 0 {
		t.Fatal("expected at least one batch PUT")
	}
	if gets == 0 {
		t.Fatal("expected a verification GET after the batch PUT (plan section 8)")
	}
}

func TestBatchMode_PartialFailure_OnlyMismatchedItemStaysPending(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"111"}},
		{nmID: 2, chrtID: 200, skus: []string{"222"}},
	}
	// "222" silently fails to apply (simulating the documented "invalid
	// item still 204s" API limitation), "111" applies normally.
	fw.applyPuts = false

	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n222;20\n")
	if err := e.SetSyncMode(config.SyncModeBatch); err != nil {
		t.Fatalf("SetSyncMode: %v", err)
	}
	ctx := context.Background()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)
	e.tick(ctx)

	// Manually apply only 111 to simulate partial success before the
	// verification read.
	fw.setActual(100, 10)
	fw.setActual(200, 0)

	runCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	e.dispatchOne(runCtx)

	snap := e.q.Snapshot()
	var got111, got222 queue.Item
	for _, it := range snap {
		if it.Barcode == "111" {
			got111 = it
		}
		if it.Barcode == "222" {
			got222 = it
		}
	}
	if got111.Priority != 2 {
		t.Errorf("111 got %+v, want priority 2 (verification confirmed it applied)", got111)
	}
	if got222.Priority != 1 {
		t.Errorf("222 got %+v, want priority 1 (verification found it did NOT apply)", got222)
	}
}
