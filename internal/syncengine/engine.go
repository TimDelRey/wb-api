// Package syncengine orchestrates one full sync cycle: read the CSV,
// resolve barcodes to WB's chrtId via the catalog, read WB's actual stock,
// reconcile the priority queue, and run the worker pool that drains it —
// adaptively, per plan-razrabotki.md sections 2 and 5a.
package syncengine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"wbstocks/internal/catalog"
	"wbstocks/internal/config"
	"wbstocks/internal/csvsource"
	"wbstocks/internal/queue"
	"wbstocks/internal/ratecontrol"
	"wbstocks/internal/state"
	"wbstocks/internal/wbclient"
)

// maxBatchItems mirrors WB's documented PUT batch limit (1..1000 items per
// request) for the reserve batch sync mode (plan section 8).
const maxBatchItems = 1000

// Logger is the minimal logging surface the engine needs; internal/applog's
// Writer satisfies it, and tests use a simpler in-memory implementation.
type Logger interface {
	Infof(format string, args ...any)
	Errorf(format string, args ...any)
}

// CheckResult is one line of a self-check ("Проверка") report.
type CheckResult struct {
	Name   string
	OK     bool
	Detail string
}

// Status is the read model the web UI renders.
type Status struct {
	Halted             bool
	HaltReason         string
	LastTickAt         time.Time
	LastTickDuration   time.Duration
	TickInProgress     bool      // a CSV->WB reconcile pass is running right now
	TickStartedAt      time.Time // start of the running pass (zero when idle)
	NextTickAt         time.Time // when the scheduler will read the CSV next
	SyncInterval       time.Duration
	PaceInterval       time.Duration // learned minimum spacing between WB requests (0 = pacing off)
	CooldownUntil      time.Time     // WB asked us to pause until then (zero = no pause)
	Counts             queue.Counts
	AchievedPerMinute  float64
	ConcurrencyLimit   int
	SyncMode           config.SyncMode
	WarehouseID        int64
	CatalogLastRefresh time.Time
	CatalogLastError   string
	CSVStatus          string
	CSVSkipped         []csvsource.SkippedRow
}

// Engine ties every package together into the running service.
type Engine struct {
	cfg       config.Config
	q         *queue.Queue
	cat       *catalog.Catalog
	client    *wbclient.Client
	rate      *ratecontrol.Controller
	logger    Logger
	statePath string

	tickMu sync.Mutex

	mu          sync.Mutex
	halted      bool
	haltReason  string
	warehouseID int64
	syncMode    config.SyncMode

	lastTickAt       time.Time
	lastTickDuration time.Duration
	tickInProgress   bool
	tickStartedAt    time.Time
	nextTickAt       time.Time
	csvStatus        string
	csvSkipped       []csvsource.SkippedRow

	// testHookBeforeReconcile, if set, runs synchronously right before a
	// tick calls queue.Reconcile. It exists only so tests can make a tick
	// artificially slow to prove overlapping ticks are refused, without
	// adding any production-facing hook.
	testHookBeforeReconcile func()
}

// New wires an Engine from its already-constructed dependencies.
func New(cfg config.Config, q *queue.Queue, cat *catalog.Catalog, client *wbclient.Client, rate *ratecontrol.Controller, logger Logger, statePath string) *Engine {
	return &Engine{
		cfg:         cfg,
		q:           q,
		cat:         cat,
		client:      client,
		rate:        rate,
		logger:      logger,
		statePath:   statePath,
		warehouseID: cfg.WarehouseID,
		syncMode:    cfg.SyncMode,
		csvStatus:   "unknown",
	}
}

// --- warehouse ---

// ResolveWarehouseID sets the warehouse to operate on: the configured
// value, or, if none was configured (WarehouseID == 0), the seller's sole
// warehouse. Ambiguity (zero or more than one) is a startup error — this is
// exactly the kind of "can't be undone, could reasonably go either way"
// choice a human should make via WB_WAREHOUSE_ID, not a guess.
func (e *Engine) ResolveWarehouseID(ctx context.Context) error {
	configured := e.cfg.WarehouseID
	if configured != 0 {
		e.setWarehouseID(configured)
		return nil
	}
	whs, res, err := e.client.GetWarehouses(ctx)
	if err != nil {
		return fmt.Errorf("syncengine: list warehouses: %w", err)
	}
	if res.Class != wbclient.ClassSuccess {
		return fmt.Errorf("syncengine: list warehouses: HTTP %d: %s", res.HTTPStatus, res.Message)
	}
	if len(whs) != 1 {
		return fmt.Errorf("syncengine: WB_WAREHOUSE_ID is not set and %d warehouses were found (need exactly 1 to auto-detect); set WB_WAREHOUSE_ID explicitly", len(whs))
	}
	e.setWarehouseID(whs[0].ID)
	e.logger.Infof("auto-detected warehouse id %d (%s)", whs[0].ID, whs[0].Name)
	return nil
}

func (e *Engine) setWarehouseID(id int64) {
	e.mu.Lock()
	e.warehouseID = id
	e.mu.Unlock()
}

// WarehouseID returns the warehouse currently in use.
func (e *Engine) WarehouseID() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.warehouseID
}

// --- halt (401/403/404 per plan section 6) ---

func (e *Engine) setHalted(reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.halted {
		return // keep the first reason; it's the one that matters
	}
	e.halted = true
	e.haltReason = reason
	e.logger.Errorf("SYNC HALTED: %s", reason)
}

// Halted reports whether the engine has stopped dispatching due to a
// config-level problem (bad token, blocked access, wrong URL), and why.
func (e *Engine) Halted() (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.halted, e.haltReason
}

// --- sync mode (runtime-togglable from the UI, default single-item) ---

// CurrentSyncMode returns the mode currently in effect.
func (e *Engine) CurrentSyncMode() config.SyncMode {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.syncMode
}

// SetSyncMode switches between per-item (default, required by the
// assignment) and batch (manual fallback, plan section 8) sending.
func (e *Engine) SetSyncMode(mode config.SyncMode) error {
	if mode != config.SyncModeSingle && mode != config.SyncModeBatch {
		return fmt.Errorf("syncengine: unknown sync mode %q", mode)
	}
	e.mu.Lock()
	e.syncMode = mode
	e.mu.Unlock()
	e.logger.Infof("sync mode switched to %s", mode)
	return nil
}

// --- status / self-check ---

// Items returns a snapshot of every tracked product, for the status page's
// table and search. Safe to call from any goroutine.
func (e *Engine) Items() []queue.Item {
	return e.q.Snapshot()
}

// Status returns a snapshot for the web UI.
func (e *Engine) Status() Status {
	e.mu.Lock()
	s := Status{
		Halted:           e.halted,
		HaltReason:       e.haltReason,
		LastTickAt:       e.lastTickAt,
		LastTickDuration: e.lastTickDuration,
		TickInProgress:   e.tickInProgress,
		TickStartedAt:    e.tickStartedAt,
		NextTickAt:       e.nextTickAt,
		SyncInterval:     e.cfg.SyncInterval,
		PaceInterval:     e.rate.Interval(),
		CooldownUntil:    e.rate.CooldownUntil(),
		ConcurrencyLimit: e.rate.Limit(),
		SyncMode:         e.syncMode,
		WarehouseID:      e.warehouseID,
		CSVStatus:        e.csvStatus,
		CSVSkipped:       append([]csvsource.SkippedRow(nil), e.csvSkipped...),
	}
	e.mu.Unlock()

	s.Counts = e.q.Counts()
	s.AchievedPerMinute = e.rate.AchievedPerMinute(time.Now())
	s.CatalogLastRefresh = e.cat.LastRefresh()
	if err := e.cat.LastError(); err != nil {
		s.CatalogLastError = err.Error()
	}
	return s
}

// SelfCheck is the "Проверка" step the assignment requires before
// accepting a submission: a live round-trip to all three configured API
// addresses with the configured token.
func (e *Engine) SelfCheck(ctx context.Context) []CheckResult {
	var out []CheckResult
	ping := func(name string, fn func(context.Context) wbclient.Response) {
		res := fn(ctx)
		out = append(out, CheckResult{
			Name:   name,
			OK:     res.Class == wbclient.ClassSuccess,
			Detail: fmt.Sprintf("HTTP %d %s", res.HTTPStatus, res.Message),
		})
	}
	ping("content-api", e.client.PingContent)
	ping("marketplace-api", e.client.PingMarketplace)
	ping("common-api", e.client.PingCommon)

	whs, res, err := e.client.GetWarehouses(ctx)
	switch {
	case err != nil:
		out = append(out, CheckResult{Name: "warehouses", OK: false, Detail: err.Error()})
	case res.Class != wbclient.ClassSuccess:
		out = append(out, CheckResult{Name: "warehouses", OK: false, Detail: fmt.Sprintf("HTTP %d %s", res.HTTPStatus, res.Message)})
	default:
		out = append(out, CheckResult{Name: "warehouses", OK: true, Detail: fmt.Sprintf("found %d warehouse(s)", len(whs))})
	}
	return out
}

// --- tick: CSV -> catalog resolve -> actual read -> reconcile ---

// maxReadAttempts bounds how many times one stock-read chunk is retried
// within a tick when WB throttles it.
const maxReadAttempts = 4

// readStocksGated reads actual stock for one chunk of chrtIds through the
// same rate gate the writes use. Reads draw on the same marketplace budget
// as PUTs; firing them ungated straight into a 429 ban both fails the read
// and prolongs the ban for everything else. A throttled read waits out the
// cooldown and is retried a few times. ok is false if no usable answer was
// obtained (res then describes the last response, e.g. a fatal 401).
func (e *Engine) readStocksGated(ctx context.Context, chunk []int64) (map[int64]int64, wbclient.Response, bool) {
	var last wbclient.Response
	for attempt := 1; attempt <= maxReadAttempts; attempt++ {
		if !e.waitForSlot(ctx) {
			return nil, last, false
		}
		amounts, res, err := e.client.GetStocks(ctx, e.WarehouseID(), chunk)
		e.rate.Release()
		now := time.Now()
		if err != nil {
			e.logger.Errorf("read actual stocks: %v", err)
			return nil, res, false
		}
		last = res
		switch res.Class {
		case wbclient.ClassSuccess:
			e.rate.OnSuccess(now)
			return amounts, res, true
		case wbclient.ClassRetry:
			if res.HTTPStatus == 409 || res.HTTPStatus == 429 {
				e.rate.OnThrottled(now, res.RetryAfter)
			}
			e.logger.Errorf("read actual stocks: HTTP %d (attempt %d/%d): %s", res.HTTPStatus, attempt, maxReadAttempts, res.Message)
		default:
			e.logger.Errorf("read actual stocks: HTTP %d: %s", res.HTTPStatus, res.Message)
			return nil, res, false
		}
	}
	return nil, last, false
}

func (e *Engine) setNextTickAt(t time.Time) {
	e.mu.Lock()
	e.nextTickAt = t
	e.mu.Unlock()
}

// tick runs exactly one reconciliation cycle. Overlapping calls are
// refused rather than queued: if the previous tick is still running when
// this one is invoked (e.g. the ticker fired again before a slow cycle
// finished), this call logs and returns immediately rather than running
// concurrently with it — the race this guards against is explicit in
// research-wb-stocks.md ("параллельные запуски").
func (e *Engine) tick(ctx context.Context) error {
	if !e.tickMu.TryLock() {
		e.logger.Infof("tick skipped: a previous tick is still running")
		return nil
	}
	defer e.tickMu.Unlock()

	start := time.Now()
	e.mu.Lock()
	e.tickInProgress = true
	e.tickStartedAt = start
	e.mu.Unlock()
	err := e.doTick(ctx)
	e.mu.Lock()
	e.tickInProgress = false
	e.tickStartedAt = time.Time{}
	e.lastTickAt = start
	e.lastTickDuration = time.Since(start)
	e.mu.Unlock()
	return err
}

func (e *Engine) doTick(ctx context.Context) error {
	desired := map[string]int64{}
	csvRes, err := csvsource.Read(e.cfg.StocksCSVPath)
	switch {
	case err == nil:
		for _, it := range csvRes.Items {
			desired[it.Barcode] = it.Qty
		}
		e.setCSVStatus("ok", csvRes.Skipped)
		if len(csvRes.Skipped) > 0 {
			e.logger.Errorf("csv: skipped %d malformed row(s)", len(csvRes.Skipped))
		}
	case errors.Is(err, csvsource.ErrEmptyOrMissing):
		e.logger.Infof("stocks file missing or empty: zeroing every previously known item")
		e.setCSVStatus("missing_or_empty", nil)
		// desired stays empty: Reconcile's "missing from file -> 0" rule
		// does the rest, uniformly with a single disappearing row.
	default:
		e.logger.Errorf("csv read error: %v (keeping previous priorities for this tick)", err)
		e.setCSVStatus("read_error", nil)
		return err
	}

	// Actual stock must be (re)read for every barcode we might need to
	// compare, including ones no longer in the file (they still need the
	// zero-rule comparison) — see plan section 2.
	known := make(map[string]struct{}, len(desired))
	for b := range desired {
		known[b] = struct{}{}
	}
	for _, it := range e.q.Snapshot() {
		known[it.Barcode] = struct{}{}
	}

	catalogSnap := e.cat.Snapshot()
	resolved := make(map[string]int64, len(known))
	chrtToBarcodes := map[int64][]string{}
	for b := range known {
		if id, ok := catalogSnap[b]; ok {
			resolved[b] = id
			chrtToBarcodes[id] = append(chrtToBarcodes[id], b)
		}
	}
	chrtIDs := make([]int64, 0, len(chrtToBarcodes))
	for id := range chrtToBarcodes {
		chrtIDs = append(chrtIDs, id)
	}

	actual := make(map[string]int64, len(known))
	batchSize := e.cfg.StocksReadBatchSize
	if batchSize <= 0 {
		batchSize = 1000
	}
	for i := 0; i < len(chrtIDs); i += batchSize {
		end := i + batchSize
		if end > len(chrtIDs) {
			end = len(chrtIDs)
		}
		chunk := chrtIDs[i:end]
		amounts, res, ok := e.readStocksGated(ctx, chunk)
		if !ok {
			if res.Class == wbclient.ClassFatal {
				reason := fmt.Sprintf("read actual stocks: HTTP %d: %s", res.HTTPStatus, res.Message)
				e.setHalted(reason)
				return errors.New(reason)
			}
			continue
		}
		for chrtID, qty := range amounts {
			for _, b := range chrtToBarcodes[chrtID] {
				actual[b] = qty
			}
		}
	}

	if e.testHookBeforeReconcile != nil {
		e.testHookBeforeReconcile()
	}
	e.q.Reconcile(time.Now(), desired, actual, resolved)

	e.persistState()
	return nil
}

func (e *Engine) setCSVStatus(status string, skipped []csvsource.SkippedRow) {
	e.mu.Lock()
	e.csvStatus = status
	e.csvSkipped = skipped
	e.mu.Unlock()
}

func (e *Engine) persistState() {
	st := e.Status()
	snap := state.Snapshot{
		SavedAt:           time.Now(),
		LastTickAt:        st.LastTickAt,
		LastTickDuration:  st.LastTickDuration,
		Counts:            st.Counts,
		AchievedPerMinute: st.AchievedPerMinute,
		ConcurrencyLimit:  st.ConcurrencyLimit,
		SyncMode:          string(st.SyncMode),
		Halted:            st.Halted,
		HaltReason:        st.HaltReason,
		SkippedCSVRows:    st.CSVSkipped,
		Items:             e.q.Snapshot(),
	}
	if err := state.Save(e.statePath, snap); err != nil {
		e.logger.Errorf("persist state: %v", err)
	}
}

// --- dispatch ---

// dispatchOne performs exactly one unit of dispatch work (one single-item
// send, or one batch-send-plus-verify round), according to the currently
// selected sync mode. It blocks briefly waiting for work if the queue is
// empty, bounded by ctx.
func (e *Engine) dispatchOne(ctx context.Context) {
	if e.CurrentSyncMode() == config.SyncModeBatch {
		e.dispatchOneBatch(ctx)
		return
	}
	e.dispatchOneSingle(ctx)
}

func (e *Engine) dispatchOneSingle(ctx context.Context) {
	job, ok := e.q.Next(ctx)
	if !ok {
		return
	}
	if !e.waitForSlot(ctx) {
		e.q.Complete(job, time.Now(), queue.Result{Outcome: queue.OutcomeRetry, Err: ctx.Err()})
		return
	}
	res := e.client.PutStock(ctx, e.WarehouseID(), job.ChrtID, job.SentQty)
	e.rate.Release()
	now := time.Now()
	e.finishSingle(job, now, res)
}

func (e *Engine) finishSingle(job queue.Job, now time.Time, res wbclient.Response) {
	switch res.Class {
	case wbclient.ClassSuccess:
		e.rate.OnSuccess(now)
		e.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeSuccess, HTTPStatus: res.HTTPStatus})
	case wbclient.ClassRetry:
		if res.HTTPStatus == 409 || res.HTTPStatus == 429 {
			e.rate.OnThrottled(now, res.RetryAfter)
		}
		e.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus, Err: messageErr(res.Message)})
	case wbclient.ClassAttention:
		e.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeAttention, HTTPStatus: res.HTTPStatus, AttentionReason: res.Message})
	case wbclient.ClassFatal:
		e.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus})
		e.setHalted(fmt.Sprintf("stock update: HTTP %d: %s", res.HTTPStatus, res.Message))
	}
}

func (e *Engine) dispatchOneBatch(ctx context.Context) {
	jobs := e.collectBatch(ctx, maxBatchItems)
	if len(jobs) == 0 {
		return
	}
	if !e.waitForSlot(ctx) {
		now := time.Now()
		for _, j := range jobs {
			e.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry, Err: ctx.Err()})
		}
		return
	}

	updates := make([]wbclient.StockUpdate, 0, len(jobs))
	for _, j := range jobs {
		updates = append(updates, wbclient.StockUpdate{ChrtID: j.ChrtID, Amount: j.SentQty})
	}
	res := e.client.PutStocksBatch(ctx, e.WarehouseID(), updates)
	e.rate.Release()
	now := time.Now()

	if res.Class != wbclient.ClassSuccess {
		if res.HTTPStatus == 409 || res.HTTPStatus == 429 {
			e.rate.OnThrottled(now, res.RetryAfter)
		}
		if res.Class == wbclient.ClassFatal {
			e.setHalted(fmt.Sprintf("batch stock update: HTTP %d: %s", res.HTTPStatus, res.Message))
		}
		for _, j := range jobs {
			e.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus, Err: messageErr(res.Message)})
		}
		return
	}
	e.rate.OnSuccess(now)

	// Verify per plan section 8: a batch 2xx doesn't tell us which items
	// actually applied, so re-read and compare.
	chrtIDs := make([]int64, 0, len(jobs))
	for _, j := range jobs {
		chrtIDs = append(chrtIDs, j.ChrtID)
	}
	actual, vres, err := e.client.GetStocks(ctx, e.WarehouseID(), chrtIDs)
	if err != nil || vres.Class != wbclient.ClassSuccess {
		e.logger.Errorf("batch verification read failed: %v (status class %s)", err, vres.Class)
		for _, j := range jobs {
			e.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry})
		}
		return
	}
	for _, j := range jobs {
		if amt, ok := actual[j.ChrtID]; ok && amt == j.SentQty {
			e.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeSuccess, HTTPStatus: res.HTTPStatus})
		} else {
			e.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus})
		}
	}
}

// collectBatch gathers up to max jobs: it waits briefly for at least one,
// then drains whatever else is immediately available without waiting
// further, so a near-empty queue doesn't force a long-held partial batch.
func (e *Engine) collectBatch(ctx context.Context, max int) []queue.Job {
	firstCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	job, ok := e.q.Next(firstCtx)
	cancel()
	if !ok {
		return nil
	}
	jobs := []queue.Job{job}
	// Drain whatever else is already sitting in the heap: a non-blocking
	// poll, not a Next call on a short timeout. The latter is racy — a
	// goroutine-scheduling hiccup can make even an already-available item
	// miss an arbitrarily generous deadline under load, silently shrinking
	// the batch for reasons that have nothing to do with there being no
	// more work.
	for len(jobs) < max {
		j, ok := e.q.TryNext()
		if !ok {
			break
		}
		jobs = append(jobs, j)
	}
	return jobs
}

// waitForSlot blocks until the rate controller grants a concurrency slot,
// or ctx is done (in which case it returns false and grants nothing).
func (e *Engine) waitForSlot(ctx context.Context) bool {
	for {
		if e.rate.TryAcquire(time.Now()) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func messageErr(msg string) error {
	if msg == "" {
		return nil
	}
	return errors.New(msg)
}

// worker repeatedly dispatches until ctx is done, pausing while halted.
func (e *Engine) worker(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		if halted, _ := e.Halted(); halted {
			select {
			case <-ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		e.dispatchOne(ctx)
	}
}

// maxWorkers caps the dispatcher goroutines. Each worker claims a job from
// the queue before waiting for a rate slot, so a large pool would show
// dozens of items as "in flight" that are really just waiting their turn;
// with request pacing, more than a handful of workers buys nothing.
const maxWorkers = 8

func workerCount(ceiling int) int {
	if ceiling > maxWorkers {
		ceiling = maxWorkers
	}
	if ceiling < 1 {
		ceiling = 1
	}
	return ceiling
}

// --- run modes ---

// RunOnce performs the config-/catalog-/warehouse-setup, exactly one tick,
// and then drains priority 1 completely (or until ctx is done, or the
// engine halts) before returning. This is the service's "один проход" mode.
func (e *Engine) RunOnce(ctx context.Context) error {
	if err := e.ResolveWarehouseID(ctx); err != nil {
		return err
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		e.logger.Errorf("catalog refresh: %v", err)
	}
	if err := e.tick(ctx); err != nil {
		return err
	}

	drainCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	workers := workerCount(e.cfg.MaxInFlightCeiling)
	if workers < 1 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.worker(drainCtx)
		}()
	}

	for {
		c := e.q.Counts()
		if halted, _ := e.Halted(); halted {
			break
		}
		if c.Priority1 == 0 && c.InFlight == 0 {
			break
		}
		select {
		case <-ctx.Done():
			cancel()
			wg.Wait()
			e.persistState()
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	wg.Wait()
	// The tick's persisted snapshot only reflects priorities as they stood
	// before dispatch; -once (and the assignment's "Проверка" + one-pass
	// check) need the status page to show what the drain actually
	// achieved, so persist once more now that it's finished.
	e.persistState()
	return nil
}

// Run starts the continuous service: an initial tick, a worker pool, and
// tickers for periodic re-sync and catalog refresh. It blocks until ctx is
// done.
func (e *Engine) Run(ctx context.Context) error {
	if err := e.ResolveWarehouseID(ctx); err != nil {
		return err
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		e.logger.Errorf("initial catalog refresh: %v", err)
	}
	if err := e.tick(ctx); err != nil {
		e.logger.Errorf("initial tick: %v", err)
	}

	var wg sync.WaitGroup
	workers := workerCount(e.cfg.MaxInFlightCeiling)
	if workers < 1 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.worker(ctx)
		}()
	}

	syncTicker := time.NewTicker(e.cfg.SyncInterval)
	defer syncTicker.Stop()
	e.setNextTickAt(time.Now().Add(e.cfg.SyncInterval))
	catalogTicker := time.NewTicker(e.cfg.CatalogRefreshInterval)
	defer catalogTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case <-syncTicker.C:
			e.setNextTickAt(time.Now().Add(e.cfg.SyncInterval))
			if err := e.tick(ctx); err != nil {
				e.logger.Errorf("tick: %v", err)
			}
		case <-catalogTicker.C:
			if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
				e.logger.Errorf("catalog refresh: %v", err)
			}
		}
	}
}
