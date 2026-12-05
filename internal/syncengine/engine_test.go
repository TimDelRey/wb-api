package syncengine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wbstocks/internal/catalog"
	"wbstocks/internal/config"
	"wbstocks/internal/queue"
	"wbstocks/internal/ratecontrol"
	"wbstocks/internal/state"
	"wbstocks/internal/wbclient"
)

// testLogger collects log lines instead of writing to a file, and is safe
// for concurrent use by the engine's background goroutines.
type testLogger struct {
	mu    sync.Mutex
	lines []string
}

func (l *testLogger) Infof(format string, args ...any) { l.add("INFO " + sprintf(format, args...)) }
func (l *testLogger) Errorf(format string, args ...any) {
	l.add("ERROR " + sprintf(format, args...))
}
func (l *testLogger) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
}
func (l *testLogger) contains(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, substr) {
			return true
		}
	}
	return false
}

func sprintf(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}

func writeCSV(t *testing.T, dir string, content string) string {
	t.Helper()
	p := filepath.Join(dir, "stocks.csv")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	return p
}

func testConfig(t *testing.T, srv string, csvPath string) config.Config {
	t.Helper()
	dir := t.TempDir()
	return config.Config{
		WBToken:                "test-token",
		ContentAPIBase:         srv,
		MarketplaceAPIBase:     srv,
		CommonAPIBase:          srv,
		WarehouseID:            555,
		StocksCSVPath:          csvPath,
		HTTPAddr:               ":0",
		StateFilePath:          filepath.Join(dir, "state.json"),
		LogFilePath:            filepath.Join(dir, "wb.log"),
		SyncInterval:           50 * time.Millisecond,
		CatalogRefreshInterval: time.Hour, // tests trigger refresh explicitly unless noted
		HTTPRequestTimeout:     2 * time.Second,
		SyncMode:               config.SyncModeSingle,
		StartInFlight:          2,
		MinInFlight:            1,
		MaxInFlightCeiling:     8,
		StocksReadBatchSize:    1000,
		ContentPageSize:        100,
	}
}

// buildEngineAtPath wires a real Engine against a fakeWB-backed httptest
// server, reading the CSV from an already-prepared path.
func buildEngineAtPath(t *testing.T, fw *fakeWB, csvPath string) (*Engine, *httptest.Server) {
	return buildEngineAtPathWith(t, fw, csvPath, nil)
}

// buildEngineAtPathWith is buildEngineAtPath with a hook to adjust the config.
func buildEngineAtPathWith(t *testing.T, fw *fakeWB, csvPath string, mutate func(*config.Config)) (*Engine, *httptest.Server) {
	t.Helper()
	srv := fw.server()
	t.Cleanup(srv.Close)

	cfg := testConfig(t, srv.URL, csvPath)
	if mutate != nil {
		mutate(&cfg)
	}

	q := queue.New()
	cat := catalog.New()
	client := wbclient.New(wbclient.Config{
		Token:              cfg.WBToken,
		ContentAPIBase:     cfg.ContentAPIBase,
		MarketplaceAPIBase: cfg.MarketplaceAPIBase,
		CommonAPIBase:      cfg.CommonAPIBase,
		HTTPClient:         srv.Client(),
		RequestTimeout:     cfg.HTTPRequestTimeout,
	})
	rate := ratecontrol.New(ratecontrol.Config{Start: cfg.StartInFlight, Min: cfg.MinInFlight, Max: cfg.MaxInFlightCeiling, GrowEvery: 3})
	logger := &testLogger{}

	e := New(cfg, q, cat, client, rate, logger, cfg.StateFilePath)
	return e, srv
}

// buildEngine wires a real Engine against a fakeWB-backed httptest server,
// writing csvContent to a fresh temp file first.
func buildEngine(t *testing.T, fw *fakeWB, csvContent string) (*Engine, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	csvPath := writeCSV(t, dir, csvContent)
	return buildEngineAtPath(t, fw, csvPath)
}

// brokenAuthServer returns the URL of a server that answers every request
// with 401, simulating an expired/invalid token.
func brokenAuthServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestResolveWarehouseID_UsesConfiguredValue(t *testing.T) {
	fw := newFakeWB()
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;5\n")
	if err := e.ResolveWarehouseID(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if e.WarehouseID() != 555 {
		t.Fatalf("WarehouseID() = %d, want 555", e.WarehouseID())
	}
}

func TestResolveWarehouseID_AutoDetectsSingleWarehouse(t *testing.T) {
	fw := newFakeWB()
	fw.warehouses = []whFixture{{id: 777, name: "Единственный"}}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;5\n")
	e.cfg.WarehouseID = 0

	if err := e.ResolveWarehouseID(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if e.WarehouseID() != 777 {
		t.Fatalf("WarehouseID() = %d, want auto-detected 777", e.WarehouseID())
	}
}

func TestResolveWarehouseID_AmbiguousWarehouses_Errors(t *testing.T) {
	fw := newFakeWB()
	fw.warehouses = []whFixture{{id: 1, name: "A"}, {id: 2, name: "B"}}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;5\n")
	e.cfg.WarehouseID = 0

	if err := e.ResolveWarehouseID(context.Background()); err == nil {
		t.Fatal("expected an error when warehouse id is ambiguous")
	}
}

func TestTick_FormsPrioritiesFromCSVAndActualStock(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"111"}},
		{nmID: 2, chrtID: 200, skus: []string{"222"}},
	}
	fw.setActual(100, 3)  // mismatched: CSV wants 10
	fw.setActual(200, 20) // matches CSV

	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n222;20\n")
	ctx := context.Background()
	if err := e.ResolveWarehouseID(ctx); err != nil {
		t.Fatalf("resolve warehouse: %v", err)
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		t.Fatalf("catalog refresh: %v", err)
	}
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}

	snap := e.q.Snapshot()
	byBarcode := map[string]queue.Item{}
	for _, it := range snap {
		byBarcode[it.Barcode] = it
	}
	if byBarcode["111"].Priority != 1 {
		t.Errorf("111: got priority %d, want 1 (mismatched)", byBarcode["111"].Priority)
	}
	if byBarcode["222"].Priority != 2 {
		t.Errorf("222: got priority %d, want 2 (already matches)", byBarcode["222"].Priority)
	}
}

func TestTick_UnresolvedBarcode_BecomesAttention(t *testing.T) {
	fw := newFakeWB() // no cards at all -> nothing resolves
	e, _ := buildEngine(t, fw, "баркод;остаток\n999;5\n")
	ctx := context.Background()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	snap := e.q.Snapshot()
	if len(snap) != 1 || !snap[0].Attention {
		t.Fatalf("got %+v, want an attention item (unresolved barcode)", snap)
	}
}

func TestTick_MissingCSV_ZeroesPreviouslyKnownItems(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	fw.setActual(100, 10)

	dir := t.TempDir()
	csvPath := writeCSV(t, dir, "баркод;остаток\n111;10\n")
	e, _ := buildEngineAtPath(t, fw, csvPath)
	ctx := context.Background()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if c := e.q.Counts(); c.Priority2 != 1 {
		t.Fatalf("expected priority2 after first tick, got %+v", c)
	}

	os.Remove(csvPath) // file disappears

	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	snap := e.q.Snapshot()
	if len(snap) != 1 || snap[0].Desired != 0 || snap[0].Priority != 1 {
		t.Fatalf("got %+v, want desired=0 priority=1 after the file disappeared", snap)
	}
	status := e.Status()
	if status.CSVStatus != "missing_or_empty" {
		t.Errorf("CSVStatus = %q, want missing_or_empty", status.CSVStatus)
	}
}

func TestTick_ReadErrorDoesNotZeroExistingItems(t *testing.T) {
	// A permission-denied-style error is NOT the same as "missing or
	// empty" and must not trigger mass zeroing (research-wb-stocks.md's
	// own stated risk).
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	fw.setActual(100, 10)

	dir := t.TempDir()
	csvPath := writeCSV(t, dir, "баркод;остаток\n111;10\n")
	e, _ := buildEngineAtPath(t, fw, csvPath)
	ctx := context.Background()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick 1: %v", err)
	}

	// Make the path a directory: os.ReadFile will fail with something
	// other than "not exist".
	os.Remove(csvPath)
	os.Mkdir(csvPath, 0o755)

	e.tick(ctx) // error expected; engine must tolerate it without panicking

	snap := e.q.Snapshot()
	if len(snap) != 1 || snap[0].Desired != 10 || snap[0].Priority != 2 {
		t.Fatalf("got %+v, want the previous good state preserved on a read error", snap)
	}
}

func TestTick_FatalDuringStockRead_Halts(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	ctx := context.Background()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)

	// Point marketplace base at a server that 401s everything.
	e.client = wbclient.New(wbclient.Config{
		Token:              "bad",
		MarketplaceAPIBase: brokenAuthServer(t),
		ContentAPIBase:     e.cfg.ContentAPIBase,
		CommonAPIBase:      e.cfg.CommonAPIBase,
	})

	e.tick(ctx)
	halted, reason := e.Halted()
	if !halted {
		t.Fatal("expected the engine to halt on a 401 during stock read")
	}
	if reason == "" {
		t.Error("expected a non-empty halt reason")
	}
}

func TestTick_SkipsOverlappingRuns(t *testing.T) {
	fw := newFakeWB()
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	ctx := context.Background()
	e.ResolveWarehouseID(ctx)

	var concurrent int32
	var maxConcurrent int32
	e.testHookBeforeReconcile = func() {
		cur := atomic.AddInt32(&concurrent, 1)
		for {
			m := atomic.LoadInt32(&maxConcurrent)
			if cur <= m || atomic.CompareAndSwapInt32(&maxConcurrent, m, cur) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		atomic.AddInt32(&concurrent, -1)
	}

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.tick(ctx)
		}()
	}
	wg.Wait()

	if atomic.LoadInt32(&maxConcurrent) > 1 {
		t.Fatalf("maxConcurrent = %d, want 1 (ticks must be serialized/skipped, never overlap)", maxConcurrent)
	}
}

func TestTick_PersistsStateSnapshot(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	fw.setActual(100, 1)
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	ctx := context.Background()
	e.ResolveWarehouseID(ctx)
	e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize)
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}

	snap, err := state.Load(e.cfg.StateFilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if snap.Counts.Total != 1 || snap.Counts.Priority1 != 1 {
		t.Fatalf("persisted state = %+v", snap)
	}
}

func TestStatus_ExposesSyncIntervalAndTickInProgress(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	ctx := context.Background()
	if err := e.ResolveWarehouseID(ctx); err != nil {
		t.Fatalf("resolve warehouse: %v", err)
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		t.Fatalf("catalog refresh: %v", err)
	}

	if got := e.Status().SyncInterval; got != e.cfg.SyncInterval {
		t.Errorf("SyncInterval = %v, want %v", got, e.cfg.SyncInterval)
	}
	if e.Status().TickInProgress {
		t.Error("TickInProgress true before any tick")
	}

	var during Status
	e.testHookBeforeReconcile = func() { during = e.Status() }
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if !during.TickInProgress {
		t.Error("TickInProgress false while a tick is running")
	}
	if during.TickStartedAt.IsZero() {
		t.Error("TickStartedAt zero while a tick is running")
	}
	if e.Status().TickInProgress {
		t.Error("TickInProgress still true after the tick finished")
	}
}

func TestStatus_NextTickAtScheduledByRun(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	e.cfg.SyncInterval = 300 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	deadline := time.Now().Add(2 * time.Second)
	for e.Status().NextTickAt.IsZero() {
		if time.Now().After(deadline) {
			t.Fatal("NextTickAt never set by Run")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !e.Status().NextTickAt.After(time.Now().Add(-time.Second)) {
		t.Errorf("NextTickAt = %v looks stale", e.Status().NextTickAt)
	}
}

// A throttled stock read must be retried after the cooldown rather than
// skipped: skipping leaves the queue blind (actual unknown => everything
// priority 1) and the next tick fires another read straight into the ban.
func TestTick_ThrottledStockRead_IsRetriedAfterCooldown(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	fw.setActual(100, 10) // already matches the CSV
	fw.getFailFirst = 2
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	e.rate = ratecontrol.New(ratecontrol.Config{Start: 2, Min: 1, Max: 8, DefaultCooldown: 20 * time.Millisecond})
	ctx := context.Background()
	if err := e.ResolveWarehouseID(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		t.Fatal(err)
	}
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	snap := e.q.Snapshot()
	if len(snap) != 1 || snap[0].Priority != 2 {
		t.Fatalf("after retried read item should be in sync (priority 2), got %+v", snap)
	}
	if _, gets, _ := fw.counts(); gets != 3 {
		t.Errorf("read attempts = %d, want 3 (2 throttled + 1 success)", gets)
	}
}

// End to end: against a server that only accepts one PUT per gap, the
// paced engine must sync everything with only a handful of 429s.
func TestRun_PacedAgainstStrictServer_SyncsAllWithFewThrottles(t *testing.T) {
	fw := newFakeWB()
	fw.minPutGap = 40 * time.Millisecond
	csv := "баркод;остаток\n"
	for i := 1; i <= 12; i++ {
		fw.cards = append(fw.cards, cardFixture{nmID: int64(i), chrtID: int64(100 + i), skus: []string{fmt.Sprintf("b%d", i)}})
		csv += fmt.Sprintf("b%d;5\n", i)
	}
	e, _ := buildEngine(t, fw, csv)
	e.cfg.SyncInterval = time.Hour
	e.rate = ratecontrol.New(ratecontrol.Config{
		Start: 4, Min: 1, Max: 8, GrowEvery: 1000, DefaultCooldown: 20 * time.Millisecond,
		StartInterval: 50 * time.Millisecond, MinInterval: 45 * time.Millisecond, MaxInterval: time.Second,
		ProbeEvery: 1000, BanThreshold: 10 * time.Second,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	deadline := time.Now().Add(5 * time.Second)
	for e.Status().Counts.Priority2 < 12 {
		if time.Now().After(deadline) {
			t.Fatalf("not all synced: %+v", e.Status().Counts)
		}
		time.Sleep(10 * time.Millisecond)
	}
	fw.mu.Lock()
	throttled := fw.throttledPuts
	fw.mu.Unlock()
	if throttled > 2 {
		t.Errorf("throttled PUTs = %d, want <= 2 with pacing", throttled)
	}
}
