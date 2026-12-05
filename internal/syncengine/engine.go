// Package syncengine orchestrates one full sync cycle: read the CSV,
// resolve barcodes to WB's chrtId via the catalog, read WB's actual stock,
// reconcile the priority queue, and run the worker pool that drains it —
// adaptively, per plan-razrabotki.md sections 2 and 5a.
package syncengine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"wbstocks/internal/catalog"
	"wbstocks/internal/config"
	"wbstocks/internal/csvsource"
	"wbstocks/internal/marking"
	"wbstocks/internal/orders"
	"wbstocks/internal/queue"
	"wbstocks/internal/ratecontrol"
	"wbstocks/internal/state"
	"wbstocks/internal/stockplan"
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

// CheckResult is one line of a self-check report.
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
	WarehouseID        int64 // main warehouse (kept for the summary line)
	Warehouses         []WarehouseStatus
	CatalogLastRefresh time.Time
	CatalogLastError   string
	CSVStatus          string
	CSVSkipped         []csvsource.SkippedRow
}

// WarehouseStatus is one warehouse's slice of the status page.
type WarehouseStatus struct {
	Name     string
	ID       int64
	Counts   queue.Counts
	Disabled bool // configured but could not be resolved to a WB warehouse
}

// warehouse is one WB warehouse with its own priority queue; the rate gate
// and the account-wide request budget are shared by all of them.
type warehouse struct {
	name     string
	id       int64
	q        *queue.Queue
	disabled bool
}

// Engine ties every package together into the running service.
type Engine struct {
	cfg       config.Config
	q         *queue.Queue // main warehouse's queue (== whs[0].q)
	cat       *catalog.Catalog
	client    *wbclient.Client
	rate      *ratecontrol.Controller
	logger    Logger
	statePath string

	tickMu sync.Mutex

	mu         sync.Mutex
	halted     bool
	haltReason string
	whs        []*warehouse // [0] main, [1] Khimki
	syncMode   config.SyncMode

	orders    *orders.Tracker
	markCodes map[string]int64 // last successfully read marking-code pool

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
	if cfg.WarehouseNameMain == "" {
		cfg.WarehouseNameMain = "Основной"
	}
	if cfg.WarehouseNameKhimki == "" {
		cfg.WarehouseNameKhimki = "Химки"
	}
	return &Engine{
		cfg:       cfg,
		q:         q,
		cat:       cat,
		client:    client,
		rate:      rate,
		logger:    logger,
		statePath: statePath,
		whs: []*warehouse{
			{name: cfg.WarehouseNameMain, id: cfg.WarehouseID, q: q},
			{name: cfg.WarehouseNameKhimki, id: cfg.WarehouseIDKhimki, q: queue.New()},
		},
		syncMode:  cfg.SyncMode,
		csvStatus: "unknown",
		orders:    orders.New(),
		markCodes: map[string]int64{},
	}
}

// --- warehouse ---

// ResolveWarehouseID resolves the main and the Khimki warehouse ids: the
// configured values, or a lookup by name in GET /api/v3/warehouses. The main
// warehouse may also be the seller's sole warehouse; if it cannot be
// determined that is a startup error (a human should set WB_WAREHOUSE_ID).
// An unresolvable Khimki warehouse is disabled (logged), its CSV rows skipped.
func (e *Engine) ResolveWarehouseID(ctx context.Context) error {
	main, khim := e.whs[0], e.whs[1]
	e.mu.Lock() // (re)start from the configured ids
	main.id, khim.id = e.cfg.WarehouseID, e.cfg.WarehouseIDKhimki
	khim.disabled = false
	e.mu.Unlock()
	var list []wbclient.Warehouse
	listed := false
	fetch := func() error {
		if listed {
			return nil
		}
		whs, res, err := e.client.GetWarehouses(ctx)
		if err != nil {
			return fmt.Errorf("syncengine: list warehouses: %w", err)
		}
		if res.Class != wbclient.ClassSuccess {
			return fmt.Errorf("syncengine: list warehouses: HTTP %d: %s", res.HTTPStatus, res.Message)
		}
		list, listed = whs, true
		return nil
	}
	byName := func(name string, skip int64) (wbclient.Warehouse, bool) {
		for _, w := range list {
			if w.ID != skip && strings.EqualFold(strings.TrimSpace(w.Name), strings.TrimSpace(name)) {
				return w, true
			}
		}
		// WB names are longer than the CSV ones ("Склад Химки" vs "Химки"):
		// fall back to a case-insensitive substring match.
		for _, w := range list {
			if w.ID != skip && strings.Contains(strings.ToLower(w.Name), strings.ToLower(strings.TrimSpace(name))) {
				return w, true
			}
		}
		return wbclient.Warehouse{}, false
	}

	if main.id == 0 {
		if err := fetch(); err != nil {
			return err
		}
		if w, ok := byName(main.name, 0); ok {
			e.setWarehouseID(0, w.ID)
		} else if len(list) == 1 {
			e.setWarehouseID(0, list[0].ID)
		} else {
			return fmt.Errorf("syncengine: WB_WAREHOUSE_ID is not set and %d warehouses were found, none named %q (need exactly 1 to auto-detect); set WB_WAREHOUSE_ID explicitly", len(list), main.name)
		}
		e.logger.Infof("resolved main warehouse %q -> id %d", main.name, e.WarehouseID())
	}

	if khim.id == 0 {
		if err := fetch(); err != nil {
			e.logger.Errorf("warehouse %q disabled: %v", khim.name, err)
			e.disableWarehouse(1)
			return nil
		}
		if w, ok := byName(khim.name, e.WarehouseID()); ok {
			e.setWarehouseID(1, w.ID)
			e.logger.Infof("resolved warehouse %q -> id %d", khim.name, w.ID)
		} else {
			e.logger.Errorf("warehouse %q not found and WB_WAREHOUSE_ID_KHIMKI is not set: its CSV rows will be skipped", khim.name)
			e.disableWarehouse(1)
		}
	}
	return nil
}

func (e *Engine) setWarehouseID(i int, id int64) {
	e.mu.Lock()
	e.whs[i].id = id
	e.mu.Unlock()
}

func (e *Engine) disableWarehouse(i int) {
	e.mu.Lock()
	e.whs[i].disabled = true
	e.mu.Unlock()
}

// activeWarehouses returns the enabled warehouses (main first).
func (e *Engine) activeWarehouses() []*warehouse {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []*warehouse
	for _, w := range e.whs {
		if !w.disabled {
			out = append(out, w)
		}
	}
	return out
}

// warehouseByCSVName maps the CSV warehouse cell to a warehouse. An empty name
// (legacy two-column file) means the main warehouse.
func (e *Engine) warehouseByCSVName(name string) (*warehouse, bool) {
	name = strings.TrimSpace(name)
	for i, w := range e.activeWarehouses() {
		if (i == 0 && name == "") || strings.EqualFold(w.name, name) {
			return w, true
		}
	}
	return nil, false
}

// WarehouseID returns the warehouse currently in use.
func (e *Engine) WarehouseID() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.whs[0].id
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
	var out []queue.Item
	for _, w := range e.activeWarehouses() {
		for _, it := range w.q.Snapshot() {
			it.Warehouse = w.name
			out = append(out, it)
		}
	}
	return out
}

func addCounts(a, b queue.Counts) queue.Counts {
	return queue.Counts{
		Total: a.Total + b.Total, Priority1: a.Priority1 + b.Priority1, Priority2: a.Priority2 + b.Priority2,
		Attention: a.Attention + b.Attention, InFlight: a.InFlight + b.InFlight, Unresolved: a.Unresolved + b.Unresolved,
	}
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
		WarehouseID:      e.whs[0].id,
		CSVStatus:        e.csvStatus,
		CSVSkipped:       append([]csvsource.SkippedRow(nil), e.csvSkipped...),
	}
	type whSnap struct {
		ws WarehouseStatus
		q  *queue.Queue
	}
	snaps := make([]whSnap, 0, len(e.whs))
	for _, w := range e.whs {
		snaps = append(snaps, whSnap{WarehouseStatus{Name: w.name, ID: w.id, Disabled: w.disabled}, w.q})
	}
	e.mu.Unlock()

	for _, sn := range snaps {
		if !sn.ws.Disabled {
			sn.ws.Counts = sn.q.Counts()
			s.Counts = addCounts(s.Counts, sn.ws.Counts)
		}
		s.Warehouses = append(s.Warehouses, sn.ws)
	}
	s.AchievedPerMinute = e.rate.AchievedPerMinute(time.Now())
	s.CatalogLastRefresh = e.cat.LastRefresh()
	if err := e.cat.LastError(); err != nil {
		s.CatalogLastError = err.Error()
	}
	return s
}

// SelfCheck is the self-check step the assignment requires before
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
func (e *Engine) readStocksGated(ctx context.Context, whID int64, chunk []int64) (map[int64]int64, wbclient.Response, bool) {
	var last wbclient.Response
	for attempt := 1; attempt <= maxReadAttempts; attempt++ {
		if !e.waitForSlot(ctx) {
			return nil, last, false
		}
		amounts, res, err := e.client.GetStocks(ctx, whID, chunk)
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
// research-wb-stocks.md (overlapping runs).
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

// fatalError marks a 401/403/404 answer: a token/config problem, not a
// transient outage.
type fatalError struct{ msg string }

func (f fatalError) Error() string { return f.msg }

// gatedOrders adapts the engine's rate gate to orders.API: every request
// waits for a slot, a throttled one is retried after the cooldown, and any
// other non-success answer becomes an error.
type gatedOrders struct{ e *Engine }

func (g gatedOrders) call(ctx context.Context, fn func() (wbclient.Response, error)) error {
	e := g.e
	var last wbclient.Response
	for attempt := 1; attempt <= maxReadAttempts; attempt++ {
		if !e.waitForSlot(ctx) {
			return ctx.Err()
		}
		res, err := fn()
		e.rate.Release()
		now := time.Now()
		if err != nil {
			return err
		}
		last = res
		switch res.Class {
		case wbclient.ClassSuccess:
			e.rate.OnSuccess(now)
			return nil
		case wbclient.ClassRetry:
			if res.HTTPStatus == 409 || res.HTTPStatus == 429 {
				e.rate.OnThrottled(now, res.RetryAfter)
			}
		case wbclient.ClassFatal:
			return fatalError{fmt.Sprintf("HTTP %d: %s", res.HTTPStatus, res.Message)}
		default:
			return fmt.Errorf("HTTP %d: %s", res.HTTPStatus, res.Message)
		}
	}
	return fmt.Errorf("HTTP %d after %d attempts: %s", last.HTTPStatus, maxReadAttempts, last.Message)
}

func (g gatedOrders) GetNewOrders(ctx context.Context) (out []wbclient.Order, err error) {
	err = g.call(ctx, func() (wbclient.Response, error) {
		var res wbclient.Response
		out, res, err = g.e.client.GetNewOrders(ctx)
		return res, err
	})
	return out, err
}

func (g gatedOrders) GetOrders(ctx context.Context, next int64, from, to time.Time, limit int) (out wbclient.OrdersPage, err error) {
	err = g.call(ctx, func() (wbclient.Response, error) {
		var res wbclient.Response
		out, res, err = g.e.client.GetOrders(ctx, next, from, to, limit)
		return res, err
	})
	return out, err
}

func (g gatedOrders) GetOrderStatuses(ctx context.Context, ids []int64) (out []wbclient.OrderStatus, err error) {
	err = g.call(ctx, func() (wbclient.Response, error) {
		var res wbclient.Response
		out, res, err = g.e.client.GetOrderStatuses(ctx, ids)
		return res, err
	})
	return out, err
}

// refreshOrders updates the active-order picture. A failure never halts the
// sync: the last known orders stay in effect and the error is logged.
func (e *Engine) refreshOrders(ctx context.Context) {
	every := e.cfg.OrdersFullRefresh
	if every <= 0 {
		every = 10 * time.Minute
	}
	lookback := e.cfg.OrdersLookbackDays
	if lookback < 1 {
		lookback = 14
	}
	now := time.Now()
	full := e.orders.NeedsFull(now, every)
	if err := e.orders.Refresh(ctx, gatedOrders{e}, now, full, lookback); err != nil {
		e.logger.Errorf("refresh orders (full=%v): %v", full, err)
		var fe fatalError
		if errors.As(err, &fe) {
			e.setHalted("orders: " + fe.msg)
		}
	}
}

// isMarked reports whether a barcode needs a marking code per order. Only
// MARKED_ARTICLES decide this: the codes file may hold codes for other
// articles (it did in the training data) and must not cap their stock.
func (e *Engine) isMarked(barcode string, vendorCodes map[string]string) bool {
	vc := strings.TrimSpace(vendorCodes[barcode])
	if vc == "" {
		return false
	}
	for _, a := range e.cfg.MarkedArticles {
		if strings.EqualFold(vc, strings.TrimSpace(a)) {
			return true
		}
	}
	return false
}

func hasRows(file map[string]map[string]int64) bool {
	for _, m := range file {
		if len(m) > 0 {
			return true
		}
	}
	return false
}

func (e *Engine) doTick(ctx context.Context) error {
	whs := e.activeWarehouses()
	file := map[string]map[string]int64{} // warehouse name -> barcode -> qty from the CSV
	for _, w := range whs {
		file[w.name] = map[string]int64{}
	}
	var skipped []csvsource.SkippedRow
	csvRes, err := csvsource.Read(e.cfg.StocksCSVPath)
	switch {
	case err == nil:
		for _, it := range csvRes.Items {
			w, ok := e.warehouseByCSVName(it.Warehouse)
			if !ok {
				skipped = append(skipped, csvsource.SkippedRow{Line: it.Line, Raw: it.Barcode + ";" + it.Warehouse, Reason: fmt.Sprintf("неизвестный склад %q", it.Warehouse)})
				continue
			}
			file[w.name][it.Barcode] = it.Qty
		}
		skipped = append(append([]csvsource.SkippedRow(nil), csvRes.Skipped...), skipped...)
		e.setCSVStatus("ok", skipped)
		if len(skipped) > 0 {
			e.logger.Errorf("csv: skipped %d malformed row(s)", len(skipped))
		}
	case errors.Is(err, csvsource.ErrEmptyOrMissing):
		e.logger.Infof("stocks file missing or empty: zeroing every previously known item")
		e.setCSVStatus("missing_or_empty", nil)
		// file stays empty: Reconcile's "missing from file -> 0" rule does
		// the rest, uniformly with a single disappearing row.
	default:
		e.logger.Errorf("csv read error: %v (keeping previous priorities for this tick)", err)
		e.setCSVStatus("read_error", nil)
		return err
	}

	// Marking-code pool (re-read every tick: codes are added by hand).
	if codes, cerr := marking.Load(e.cfg.MarkingCodesPath); cerr != nil {
		e.logger.Errorf("marking codes: %v (using last read pool)", cerr)
	} else {
		e.markCodes = codes
	}
	codes := e.markCodes

	e.refreshOrders(ctx)
	// Never publish stock computed without knowing the orders: that would
	// oversell. (An empty file still zeroes everything: 0 minus orders is 0.)
	if !e.orders.Ready() && hasRows(file) {
		e.logger.Errorf("orders not available yet: holding stock updates until they are read")
		return nil
	}
	active := e.orders.Active()

	catalogSnap := e.cat.Snapshot()
	vendorCodes := e.cat.VendorCodes()

	// Plan the quantity to publish per warehouse.
	order := make([]string, 0, len(whs))
	plannedOrders := map[string]map[string]int64{}
	marked := map[string]bool{}
	for _, w := range whs {
		order = append(order, w.name)
		plannedOrders[w.name] = map[string]int64{}
		for b := range file[w.name] {
			if chrt, ok := catalogSnap[b]; ok {
				plannedOrders[w.name][b] = active[orders.Key{WarehouseID: w.id, ChrtID: chrt}]
			}
			if e.isMarked(b, vendorCodes) {
				marked[b] = true
			}
		}
	}
	desired := stockplan.Plan(stockplan.Input{
		Warehouses: order, File: file, Orders: plannedOrders, Codes: codes, Marked: marked,
	})

	for _, w := range whs {
		if err := e.reconcileWarehouse(ctx, w, desired[w.name], catalogSnap); err != nil {
			return err
		}
	}
	e.persistState()
	return nil
}

// reconcileWarehouse reads the actual stock of every barcode this warehouse
// tracks and recomputes its queue priorities.
func (e *Engine) reconcileWarehouse(ctx context.Context, w *warehouse, desired map[string]int64, catalogSnap map[string]int64) error {
	// Actual stock must be (re)read for every barcode we might need to
	// compare, including ones no longer in the file (they still need the
	// zero-rule comparison) — see plan section 2.
	known := make(map[string]struct{}, len(desired))
	for b := range desired {
		known[b] = struct{}{}
	}
	for _, it := range w.q.Snapshot() {
		known[it.Barcode] = struct{}{}
	}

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
		amounts, res, ok := e.readStocksGated(ctx, w.id, chrtIDs[i:end])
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
	w.q.Reconcile(time.Now(), desired, actual, resolved)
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
		Items:             e.Items(),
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
	e.dispatchFor(ctx, e.whs[0])
}

// dispatchFor is dispatchOne for a specific warehouse's queue.
func (e *Engine) dispatchFor(ctx context.Context, w *warehouse) {
	if e.CurrentSyncMode() == config.SyncModeBatch {
		e.dispatchOneBatch(ctx, w)
		return
	}
	e.dispatchOneSingle(ctx, w)
}

func (e *Engine) dispatchOneSingle(ctx context.Context, w *warehouse) {
	job, ok := w.q.Next(ctx)
	if !ok {
		return
	}
	if !e.waitForSlot(ctx) {
		w.q.Complete(job, time.Now(), queue.Result{Outcome: queue.OutcomeRetry, Err: ctx.Err()})
		return
	}
	res := e.client.PutStock(ctx, w.id, job.ChrtID, job.SentQty)
	e.rate.Release()
	now := time.Now()
	e.finishSingle(w, job, now, res)
}

func (e *Engine) finishSingle(w *warehouse, job queue.Job, now time.Time, res wbclient.Response) {
	switch res.Class {
	case wbclient.ClassSuccess:
		e.rate.OnSuccess(now)
		w.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeSuccess, HTTPStatus: res.HTTPStatus})
	case wbclient.ClassRetry:
		if res.HTTPStatus == 409 || res.HTTPStatus == 429 {
			e.rate.OnThrottled(now, res.RetryAfter)
		}
		w.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus, Err: messageErr(res.Message)})
	case wbclient.ClassAttention:
		w.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeAttention, HTTPStatus: res.HTTPStatus, AttentionReason: res.Message})
	case wbclient.ClassFatal:
		w.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus})
		e.setHalted(fmt.Sprintf("stock update: HTTP %d: %s", res.HTTPStatus, res.Message))
	}
}

func (e *Engine) dispatchOneBatch(ctx context.Context, w *warehouse) {
	jobs := e.collectBatch(ctx, w, maxBatchItems)
	if len(jobs) == 0 {
		return
	}
	if !e.waitForSlot(ctx) {
		now := time.Now()
		for _, j := range jobs {
			w.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry, Err: ctx.Err()})
		}
		return
	}

	updates := make([]wbclient.StockUpdate, 0, len(jobs))
	for _, j := range jobs {
		updates = append(updates, wbclient.StockUpdate{ChrtID: j.ChrtID, Amount: j.SentQty})
	}
	res := e.client.PutStocksBatch(ctx, w.id, updates)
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
			w.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus, Err: messageErr(res.Message)})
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
	actual, vres, err := e.client.GetStocks(ctx, w.id, chrtIDs)
	if err != nil || vres.Class != wbclient.ClassSuccess {
		e.logger.Errorf("batch verification read failed: %v (status class %s)", err, vres.Class)
		for _, j := range jobs {
			w.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry})
		}
		return
	}
	for _, j := range jobs {
		if amt, ok := actual[j.ChrtID]; ok && amt == j.SentQty {
			w.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeSuccess, HTTPStatus: res.HTTPStatus})
		} else {
			w.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus})
		}
	}
}

// collectBatch gathers up to max jobs: it waits briefly for at least one,
// then drains whatever else is immediately available without waiting
// further, so a near-empty queue doesn't force a long-held partial batch.
func (e *Engine) collectBatch(ctx context.Context, w *warehouse, max int) []queue.Job {
	firstCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	job, ok := w.q.Next(firstCtx)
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
		j, ok := w.q.TryNext()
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
func (e *Engine) worker(ctx context.Context, w *warehouse) {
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
		e.dispatchFor(ctx, w)
	}
}

// maxWorkers caps the dispatcher goroutines. Each worker claims a job from
// the queue before waiting for a rate slot, so a large pool would show
// dozens of items as "in flight" that are really just waiting their turn;
// with request pacing, more than a handful of workers buys nothing.
const maxWorkers = 8

// startWorkers launches the dispatcher goroutines, split across the enabled
// warehouses (each has its own queue; the rate gate is shared).
func (e *Engine) startWorkers(ctx context.Context, wg *sync.WaitGroup) {
	whs := e.activeWarehouses()
	per := (workerCount(e.cfg.MaxInFlightCeiling) + len(whs) - 1) / len(whs)
	if per < 1 {
		per = 1
	}
	for _, w := range whs {
		for i := 0; i < per; i++ {
			wg.Add(1)
			go func(w *warehouse) {
				defer wg.Done()
				e.worker(ctx, w)
			}(w)
		}
	}
}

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
// engine halts) before returning. This is the service's one-pass mode.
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
	e.startWorkers(drainCtx, &wg)

	for {
		c := e.Status().Counts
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
	// before dispatch; -once (and the assignment's self-check + one-pass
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
	e.startWorkers(ctx, &wg)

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
