package queue

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func mustNext(t *testing.T, q *Queue, timeout time.Duration) Job {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	job, ok := q.Next(ctx)
	if !ok {
		t.Fatal("Next: expected a job, got none before timeout")
	}
	return job
}

func TestReconcile_MismatchGoesToPriority1(t *testing.T) {
	q := New()
	now := time.Now()
	q.Reconcile(now,
		map[string]int64{"111": 10},
		map[string]int64{"111": 3},
		map[string]int64{"111": 555},
	)
	snap := q.Snapshot()
	if len(snap) != 1 || snap[0].Priority != 1 {
		t.Fatalf("got %+v, want single item at priority 1", snap)
	}
}

func TestReconcile_MatchGoesToPriority2_NotDispatched(t *testing.T) {
	q := New()
	now := time.Now()
	q.Reconcile(now,
		map[string]int64{"111": 10},
		map[string]int64{"111": 10},
		map[string]int64{"111": 555},
	)
	snap := q.Snapshot()
	if len(snap) != 1 || snap[0].Priority != 2 {
		t.Fatalf("got %+v, want single item at priority 2", snap)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, ok := q.Next(ctx); ok {
		t.Fatal("Next returned a job for a priority-2 item")
	}
}

func TestReconcile_NoActualYet_IsConservativelyPriority1(t *testing.T) {
	q := New()
	now := time.Now()
	// barcode has a resolved chrtId but no actual-stock reading came back
	// (e.g. the read batch failed) -> must not be silently treated as "in sync".
	q.Reconcile(now,
		map[string]int64{"111": 10},
		map[string]int64{}, // no actual data
		map[string]int64{"111": 555},
	)
	snap := q.Snapshot()
	if len(snap) != 1 || snap[0].Priority != 1 {
		t.Fatalf("got %+v, want priority 1 when actual stock is unknown", snap)
	}
}

func TestReconcile_UnresolvedBarcode_IsAttentionAndNotDispatched(t *testing.T) {
	q := New()
	now := time.Now()
	q.Reconcile(now,
		map[string]int64{"111": 10},
		map[string]int64{},
		map[string]int64{}, // no chrtId mapping found for "111"
	)
	snap := q.Snapshot()
	if len(snap) != 1 || !snap[0].Attention {
		t.Fatalf("got %+v, want attention item (unresolved barcode)", snap)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, ok := q.Next(ctx); ok {
		t.Fatal("Next dispatched an item with no resolved chrtId")
	}
}

func TestReconcile_MissingFromNewFile_TreatedAsDesiredZero(t *testing.T) {
	q := New()
	t0 := time.Now()
	q.Reconcile(t0,
		map[string]int64{"111": 10},
		map[string]int64{"111": 10},
		map[string]int64{"111": 555},
	)
	// "111" no longer present in the new file -> desired becomes 0.
	q.Reconcile(t0.Add(time.Minute),
		map[string]int64{},
		map[string]int64{"111": 10}, // WB still has old value
		map[string]int64{"111": 555},
	)
	snap := q.Snapshot()
	if len(snap) != 1 {
		t.Fatalf("got %+v, want the item retained with desired=0", snap)
	}
	if snap[0].Desired != 0 || snap[0].Priority != 1 {
		t.Fatalf("got %+v, want desired=0 and priority 1 (needs zeroing)", snap[0])
	}
}

func TestDirtySince_FIFOOrderingWithinPriority1(t *testing.T) {
	q := New()
	t0 := time.Now()
	// "old" becomes dirty first...
	q.Reconcile(t0, map[string]int64{"old": 1}, map[string]int64{}, map[string]int64{"old": 1})
	// ...then "new" appears a bit later.
	q.Reconcile(t0.Add(time.Second),
		map[string]int64{"old": 1, "new": 1},
		map[string]int64{},
		map[string]int64{"old": 1, "new": 2},
	)

	job1 := mustNext(t, q, time.Second)
	if job1.Barcode != "old" {
		t.Fatalf("first dispatched = %q, want %q (oldest dirty_since first)", job1.Barcode, "old")
	}
	job2 := mustNext(t, q, time.Second)
	if job2.Barcode != "new" {
		t.Fatalf("second dispatched = %q, want %q", job2.Barcode, "new")
	}
}

func TestComplete_Success_MovesToPriority2AndStopsDispatching(t *testing.T) {
	q := New()
	now := time.Now()
	q.Reconcile(now, map[string]int64{"111": 10}, map[string]int64{"111": 3}, map[string]int64{"111": 555})

	job := mustNext(t, q, time.Second)
	q.Complete(job, now.Add(time.Millisecond), Result{Outcome: OutcomeSuccess, HTTPStatus: 200})

	snap := q.Snapshot()
	if snap[0].Priority != 2 || snap[0].InFlight {
		t.Fatalf("got %+v, want priority 2, not in-flight", snap[0])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, ok := q.Next(ctx); ok {
		t.Fatal("item dispatched again right after a successful completion")
	}
}

func TestComplete_RetryableFailure_StaysPriority1AndRedispatches(t *testing.T) {
	q := New()
	now := time.Now()
	q.Reconcile(now, map[string]int64{"111": 10}, map[string]int64{"111": 3}, map[string]int64{"111": 555})

	job := mustNext(t, q, time.Second)
	q.Complete(job, now.Add(time.Millisecond), Result{Outcome: OutcomeRetry, HTTPStatus: 409, Err: context.DeadlineExceeded})

	job2 := mustNext(t, q, time.Second)
	if job2.Barcode != "111" {
		t.Fatalf("expected the same item to be redispatched, got %+v", job2)
	}
}

func TestComplete_BusinessError_GoesToAttentionAndStaysOutUntilDesiredChanges(t *testing.T) {
	q := New()
	now := time.Now()
	q.Reconcile(now, map[string]int64{"111": 10}, map[string]int64{"111": 3}, map[string]int64{"111": 555})

	job := mustNext(t, q, time.Second)
	q.Complete(job, now, Result{Outcome: OutcomeAttention, HTTPStatus: 422, AttentionReason: "validation error"})

	snap := q.Snapshot()
	if !snap[0].Attention {
		t.Fatalf("got %+v, want attention", snap[0])
	}

	// Same desired value again next cycle: must stay excluded.
	q.Reconcile(now.Add(time.Minute), map[string]int64{"111": 10}, map[string]int64{"111": 3}, map[string]int64{"111": 555})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, ok := q.Next(ctx); ok {
		t.Fatal("attention item was redispatched without its desired quantity changing")
	}

	// Desired quantity changes -> treated as a new case, re-enters priority 1.
	q.Reconcile(now.Add(2*time.Minute), map[string]int64{"111": 20}, map[string]int64{"111": 3}, map[string]int64{"111": 555})
	job2 := mustNext(t, q, time.Second)
	if job2.Barcode != "111" {
		t.Fatalf("expected item back in rotation after desired changed, got %+v", job2)
	}
	snap = q.Snapshot()
	if snap[0].Attention {
		t.Fatal("attention flag should have cleared once desired changed")
	}
}

func TestComplete_StaleSend_DesiredChangedWhileInFlight_StaysPriority1(t *testing.T) {
	q := New()
	now := time.Now()
	q.Reconcile(now, map[string]int64{"111": 10}, map[string]int64{"111": 3}, map[string]int64{"111": 555})

	job := mustNext(t, q, time.Second) // claims SentQty=10

	// Desired changes to 15 while the request for 10 is still in flight.
	q.Reconcile(now.Add(time.Second), map[string]int64{"111": 15}, map[string]int64{"111": 3}, map[string]int64{"111": 555})

	// The in-flight request for the OLD value (10) now succeeds.
	q.Complete(job, now.Add(2*time.Second), Result{Outcome: OutcomeSuccess, HTTPStatus: 200})

	snap := q.Snapshot()
	if snap[0].Priority != 1 {
		t.Fatalf("got %+v, want priority 1: success was for a stale desired value (10), current desired is 15", snap[0])
	}

	job2 := mustNext(t, q, time.Second)
	if job2.Barcode != "111" || job2.SentQty != 15 {
		t.Fatalf("got %+v, want a fresh dispatch for the current desired value 15", job2)
	}
}

func TestNext_SameItemNeverClaimedByTwoWorkersAtOnce(t *testing.T) {
	q := New()
	now := time.Now()
	q.Reconcile(now, map[string]int64{"111": 10}, map[string]int64{"111": 3}, map[string]int64{"111": 555})

	job := mustNext(t, q, time.Second)

	// A reconcile happens while the item is in-flight: must not re-queue it.
	q.Reconcile(now.Add(time.Second), map[string]int64{"111": 10}, map[string]int64{"111": 3}, map[string]int64{"111": 555})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, ok := q.Next(ctx); ok {
		t.Fatal("in-flight item was handed out to a second caller")
	}
	q.Complete(job, now.Add(2*time.Second), Result{Outcome: OutcomeSuccess, HTTPStatus: 200})
}

func TestNext_BlocksUntilWorkArrivesThenReturns(t *testing.T) {
	q := New()
	start := time.Now()
	done := make(chan Job, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		job, ok := q.Next(ctx)
		if ok {
			done <- job
		} else {
			close(done)
		}
	}()

	time.Sleep(50 * time.Millisecond)
	q.Reconcile(time.Now(), map[string]int64{"111": 10}, map[string]int64{"111": 3}, map[string]int64{"111": 555})

	select {
	case job, ok := <-done:
		if !ok {
			t.Fatal("Next returned no job")
		}
		if job.Barcode != "111" {
			t.Fatalf("got %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Next did not wake up after Reconcile pushed work")
	}
	_ = start
}

func TestNext_ContextCancelled_ReturnsFalsePromptly(t *testing.T) {
	q := New()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, ok := q.Next(ctx)
	if ok {
		t.Fatal("expected no job")
	}
	if time.Since(start) > time.Second {
		t.Fatal("Next took too long to notice context cancellation")
	}
}

// TestConcurrentAccess_NoRace hammers Reconcile/Next/Complete from many
// goroutines at once. Run with -race; it also asserts the core invariant
// that no barcode is ever claimed by two workers at the same time.
func TestConcurrentAccess_NoRace(t *testing.T) {
	q := New()
	const nItems = 200
	const nWorkers = 16
	const nTicks = 50

	desired := make(map[string]int64, nItems)
	resolved := make(map[string]int64, nItems)
	for i := 0; i < nItems; i++ {
		b := barcodeFor(i)
		desired[b] = int64(i % 7)
		resolved[b] = int64(1000 + i)
	}
	q.Reconcile(time.Now(), desired, map[string]int64{}, resolved)

	var inFlightSet sync.Map // barcode -> true, guards against double-claim
	var wg sync.WaitGroup
	stop := make(chan struct{})

	var attempts int64 // varies outcomes without ever starving all workers forever

	for w := 0; w < nWorkers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}

				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				job, ok := q.Next(ctx)
				cancel()
				if !ok {
					continue
				}
				if _, loaded := inFlightSet.LoadOrStore(job.Barcode, true); loaded {
					t.Errorf("barcode %s claimed concurrently by two workers", job.Barcode)
				}
				// simulate network latency
				time.Sleep(100 * time.Microsecond)
				inFlightSet.Delete(job.Barcode)

				n := atomic.AddInt64(&attempts, 1)
				outcome := OutcomeSuccess
				if n%5 == 0 {
					// Occasionally retryable, but driven by a global counter
					// rather than the item's own (static once ticking
					// stops) value, so no single item can retry forever and
					// starve the stop-check.
					outcome = OutcomeRetry
				}
				q.Complete(job, time.Now(), Result{Outcome: outcome, HTTPStatus: 200})
			}
		}(w)
	}

	for tick := 0; tick < nTicks; tick++ {
		for i := 0; i < nItems; i++ {
			b := barcodeFor(i)
			desired[b] = int64((i + tick) % 7)
		}
		q.Reconcile(time.Now(), desired, map[string]int64{}, resolved)
		time.Sleep(time.Millisecond)
	}

	close(stop)
	wg.Wait()

	_ = q.Snapshot() // must not race with concurrent map mutation either
}

func barcodeFor(i int) string {
	return "barcode-" + itoa(i)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

func TestTryNext_ReturnsImmediatelyFalseWhenEmpty(t *testing.T) {
	q := New()
	start := time.Now()
	_, ok := q.TryNext()
	if ok {
		t.Fatal("expected no job from an empty queue")
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Fatal("TryNext must never block")
	}
}

func TestTryNext_ReturnsAvailableWorkWithoutWaiting(t *testing.T) {
	q := New()
	q.Reconcile(time.Now(), map[string]int64{"111": 10}, map[string]int64{}, map[string]int64{"111": 1})
	job, ok := q.TryNext()
	if !ok || job.Barcode != "111" {
		t.Fatalf("got %+v,%v, want 111,true", job, ok)
	}
	// Claimed: a second immediate call must not return the same item again.
	if _, ok := q.TryNext(); ok {
		t.Fatal("item was returned twice")
	}
}

func TestTryNext_DrainsExactlyWhatReconcilePushed(t *testing.T) {
	q := New()
	desired := map[string]int64{}
	resolved := map[string]int64{}
	for i := 0; i < 50; i++ {
		b := barcodeFor(i)
		desired[b] = int64(i + 1)
		resolved[b] = int64(i + 1)
	}
	q.Reconcile(time.Now(), desired, map[string]int64{}, resolved)

	count := 0
	for {
		_, ok := q.TryNext()
		if !ok {
			break
		}
		count++
	}
	if count != 50 {
		t.Fatalf("drained %d items, want 50 (none lost, none duplicated)", count)
	}
}
