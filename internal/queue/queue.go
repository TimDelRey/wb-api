// Package queue implements the thread-safe priority queue that decides, on
// every sync cycle, which products most need an update sent to Wildberries.
//
// Design (see plan-razrabotki.md section 2):
//
//   - Priority 1: the quantity WB actually has for the item does not match
//     what the CSV requires (including items WB has never heard of).
//   - Priority 2: WB's actual quantity already matches — nothing to send.
//   - Within priority 1, items are ordered by dirty_since (oldest need
//     first), not by when they were last tried.
//   - A business-error response (400/422) parks an item in a separate
//     "attention" state so it stops burning the rate-limit budget on every
//     cycle; it only re-enters rotation once the CSV's requirement for it
//     actually changes.
//   - A barcode WB's catalog has no chrtId for (see internal/catalog) is
//     likewise parked in "attention" — it is technically impossible to send.
//
// Concurrency: the whole data structure (map + heap) is owned by a single
// sync.Mutex. Every exported method takes it for its full, short critical
// section; there is no path where state is read or written outside the
// lock. An item is only ever reachable from the dispatch heap OR held by
// a worker (in_flight == true) — never both — so two workers can never be
// handed the same barcode at once. Next() blocks on a sync.Cond instead of
// polling, and is woken by Reconcile/Complete whenever they add dispatchable
// work. See queue_test.go's TestConcurrentAccess_NoRace for a stress test
// run under `go test -race`.
package queue

import (
	"container/heap"
	"context"
	"sync"
	"time"
)

// Outcome classifies how a dispatch attempt ended, for Complete.
type Outcome int

const (
	// OutcomeSuccess: WB accepted the update (2xx). The item is assumed in
	// sync and moves to priority 2 until the next reconcile's real stock
	// read says otherwise.
	OutcomeSuccess Outcome = iota
	// OutcomeRetry: a transient condition (409/429/5xx/network error).
	// The item stays in priority 1 and is eligible for immediate redispatch.
	OutcomeRetry
	// OutcomeAttention: a durable, per-item business error (400/422). The
	// item is parked until its required quantity changes.
	OutcomeAttention
)

// Result is what the caller reports back to Complete after an attempt.
type Result struct {
	Outcome         Outcome
	HTTPStatus      int
	Err             error
	AttentionReason string
}

// Job is a claimed unit of work: send Barcode (identified to WB by ChrtID)
// with quantity SentQty.
type Job struct {
	Barcode string
	ChrtID  int64
	SentQty int64
}

type attentionKind int

const (
	attentionNone attentionKind = iota
	attentionUnresolved
	attentionBusiness
)

// item is the internal, mutable record. Only accessed under Queue.mu.
type item struct {
	barcode string
	chrtID  int64

	desired   int64
	actual    int64
	hasActual bool

	priority   int // 1 or 2
	dirtySince time.Time

	attention          attentionKind
	attentionReason    string
	attentionDesiredAt int64 // desired value in effect when attention was set

	inFlight bool
	sentQty  int64

	lastHTTPStatus int
	lastErr        string
	lastSyncedAt   time.Time
	updatedAt      time.Time

	heapIndex int // maintained by container/heap
}

// Item is a read-only snapshot of one product's queue state, safe to use
// after Snapshot returns (no shared pointers to internal state).
type Item struct {
	Warehouse       string // filled in by the engine; the queue itself is per-warehouse
	Barcode         string
	ChrtID          int64
	Desired         int64
	Actual          int64
	HasActual       bool
	Priority        int
	DirtySince      time.Time
	Attention       bool
	AttentionReason string
	InFlight        bool
	LastHTTPStatus  int
	LastError       string
	LastSyncedAt    time.Time
	UpdatedAt       time.Time
}

// Counts summarizes queue state for the status page.
type Counts struct {
	Total      int
	Priority1  int
	Priority2  int
	Attention  int
	InFlight   int
	Unresolved int
}

// Queue is the priority queue. Zero value is not usable; use New().
type Queue struct {
	mu   sync.Mutex
	cond *sync.Cond

	items map[string]*item
	heap  itemHeap
}

// New creates an empty, ready-to-use Queue.
func New() *Queue {
	q := &Queue{items: make(map[string]*item)}
	q.cond = sync.NewCond(&q.mu)
	return q
}

// Reconcile recomputes priorities for every known barcode from a fresh view
// of the world, gathered once per sync tick:
//
//   - desired: barcode -> quantity required by the current CSV read. Any
//     barcode previously tracked but absent here is treated as requiring 0
//     (the zero-on-missing rule applies uniformly, whether the whole file
//     was empty/missing or just this one row disappeared).
//   - actual: barcode -> quantity WB reports it currently has, for every
//     barcode whose chrtId could be resolved and read. A barcode absent
//     from this map is treated as "actual unknown", which is conservatively
//     priority 1 rather than assumed to be in sync.
//   - resolvedChrtID: barcode -> chrtId, from the product catalog. A
//     barcode absent here cannot be sent to WB at all and is parked in
//     "attention" until it resolves.
//
// In-flight items are updated (desired/actual bookkeeping) but left out of
// the dispatch heap; Complete finalizes their priority using the quantity
// that was actually sent, which may by then be stale.
func (q *Queue) Reconcile(now time.Time, desired map[string]int64, actual map[string]int64, resolvedChrtID map[string]int64) {
	q.mu.Lock()
	defer q.mu.Unlock()

	seen := make(map[string]struct{}, len(desired)+len(q.items))
	for b := range desired {
		seen[b] = struct{}{}
	}
	for b := range q.items {
		seen[b] = struct{}{}
	}

	q.heap = q.heap[:0]

	for b := range seen {
		dqty := desired[b] // zero value if absent: the zero-on-missing rule

		it, known := q.items[b]
		if !known {
			it = &item{barcode: b, dirtySince: now, updatedAt: now}
			q.items[b] = it
		}

		changed := known && it.desired != dqty
		firstSeen := !known
		it.desired = dqty
		it.updatedAt = now
		if firstSeen || changed {
			it.dirtySince = now
		}

		chrtID, resolved := resolvedChrtID[b]
		if !resolved {
			it.chrtID = 0
			it.attention = attentionUnresolved
			it.attentionReason = "barcode not found in WB product catalog (chrtId unresolved)"
			continue // never dispatchable until it resolves
		}
		it.chrtID = chrtID
		if it.attention == attentionUnresolved {
			it.attention = attentionNone
			it.attentionReason = ""
		}

		if it.inFlight {
			// Its fate is decided by the matching Complete call, using
			// whatever "desired" was current at completion time.
			continue
		}

		if it.attention == attentionBusiness {
			if changed || firstSeen || dqty != it.attentionDesiredAt {
				it.attention = attentionNone
				it.attentionReason = ""
			} else {
				continue // same requirement that was already rejected; stay parked
			}
		}

		if aqty, ok := actual[b]; ok {
			it.actual = aqty
			it.hasActual = true
		}

		if !it.hasActual || it.actual != it.desired {
			it.priority = 1
			heap.Push(&q.heap, it)
		} else {
			it.priority = 2
		}
	}

	q.cond.Broadcast()
}

// Next blocks until a priority-1, resolved, not-already-claimed item is
// available, or ctx is done. On success it marks the item in-flight (so no
// other caller can receive it) and captures the quantity being sent.
func (q *Queue) Next(ctx context.Context) (Job, bool) {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			q.mu.Lock()
			q.cond.Broadcast()
			q.mu.Unlock()
		case <-done:
		}
	}()

	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		if q.heap.Len() > 0 {
			it := heap.Pop(&q.heap).(*item)
			it.inFlight = true
			it.sentQty = it.desired
			return Job{Barcode: it.barcode, ChrtID: it.chrtID, SentQty: it.sentQty}, true
		}
		if ctx.Err() != nil {
			return Job{}, false
		}
		q.cond.Wait()
	}
}

// TryNext claims a job if one is immediately available, without ever
// waiting. Unlike Next, it never blocks and never spawns a watcher
// goroutine, so it is the right primitive for "drain whatever is already
// sitting in the heap right now" loops (e.g. batch collection) — a Next
// call with a short timeout is racy, since a goroutine scheduling delay can
// make even an already-available item miss an arbitrarily generous
// deadline under load.
func (q *Queue) TryNext() (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.heap.Len() == 0 {
		return Job{}, false
	}
	it := heap.Pop(&q.heap).(*item)
	it.inFlight = true
	it.sentQty = it.desired
	return Job{Barcode: it.barcode, ChrtID: it.chrtID, SentQty: it.sentQty}, true
}

// Complete reports the outcome of a claimed Job back to the queue.
func (q *Queue) Complete(job Job, now time.Time, result Result) {
	q.mu.Lock()
	defer q.mu.Unlock()

	it, ok := q.items[job.Barcode]
	if !ok || !it.inFlight {
		// Stale/unknown job (e.g. called twice); ignore defensively rather
		// than corrupting state neither side still owns.
		return
	}
	it.inFlight = false
	it.updatedAt = now
	it.lastHTTPStatus = result.HTTPStatus
	if result.Err != nil {
		it.lastErr = result.Err.Error()
	} else {
		it.lastErr = ""
	}

	switch result.Outcome {
	case OutcomeSuccess:
		if job.SentQty != it.desired {
			// The world moved on while this request was in flight: what we
			// successfully sent no longer satisfies the current
			// requirement. Treat it exactly like any other change of the
			// required quantity (dirty_since resets, stays priority 1).
			it.dirtySince = now
			it.priority = 1
			heap.Push(&q.heap, it)
			q.cond.Broadcast()
			return
		}
		it.actual = job.SentQty
		it.hasActual = true
		it.priority = 2
		it.lastSyncedAt = now
		// dirty_since becomes irrelevant at priority 2; leave it be, it is
		// not read again unless the item re-enters priority 1 and gets a
		// fresh timestamp then.
	case OutcomeRetry:
		it.dirtySince = now
		it.priority = 1
		heap.Push(&q.heap, it)
		q.cond.Broadcast()
	case OutcomeAttention:
		it.attention = attentionBusiness
		it.attentionReason = result.AttentionReason
		it.attentionDesiredAt = it.desired
		// Not pushed back: parked until Reconcile sees desired change.
	}
}

// Snapshot returns a point-in-time, independent copy of every tracked item.
func (q *Queue) Snapshot() []Item {
	q.mu.Lock()
	defer q.mu.Unlock()

	out := make([]Item, 0, len(q.items))
	for _, it := range q.items {
		out = append(out, Item{
			Barcode:         it.barcode,
			ChrtID:          it.chrtID,
			Desired:         it.desired,
			Actual:          it.actual,
			HasActual:       it.hasActual,
			Priority:        it.priority,
			DirtySince:      it.dirtySince,
			Attention:       it.attention != attentionNone,
			AttentionReason: it.attentionReason,
			InFlight:        it.inFlight,
			LastHTTPStatus:  it.lastHTTPStatus,
			LastError:       it.lastErr,
			LastSyncedAt:    it.lastSyncedAt,
			UpdatedAt:       it.updatedAt,
		})
	}
	return out
}

// Counts summarizes the queue for the status page without allocating a full
// snapshot.
func (q *Queue) Counts() Counts {
	q.mu.Lock()
	defer q.mu.Unlock()

	var c Counts
	c.Total = len(q.items)
	for _, it := range q.items {
		if it.inFlight {
			c.InFlight++
		}
		switch it.attention {
		case attentionUnresolved:
			c.Unresolved++
			c.Attention++
			continue
		case attentionBusiness:
			c.Attention++
			continue
		}
		if it.priority == 1 {
			c.Priority1++
		} else {
			c.Priority2++
		}
	}
	return c
}

// itemHeap orders priority-1 items oldest-dirty-first.
type itemHeap []*item

func (h itemHeap) Len() int { return len(h) }
func (h itemHeap) Less(i, j int) bool {
	return h[i].dirtySince.Before(h[j].dirtySince)
}
func (h itemHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIndex = i
	h[j].heapIndex = j
}
func (h *itemHeap) Push(x any) {
	it := x.(*item)
	it.heapIndex = len(*h)
	*h = append(*h, it)
}
func (h *itemHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return it
}
