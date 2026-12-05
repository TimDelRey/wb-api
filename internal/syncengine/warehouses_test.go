package syncengine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wbstocks/internal/config"
)

const hdr = "баркод;склад;остаток\n"

// twoWH builds an engine with both warehouses configured (555 main, 666
// Khimki), the per-warehouse fake, and one card per barcode.
func twoWH(t *testing.T, csv string, mut func(*config.Config)) (*Engine, *fakeWB) {
	t.Helper()
	fw := newFakeWB()
	fw.perWH = true
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"111"}},
		{nmID: 2, chrtID: 200, skus: []string{"222"}},
	}
	e, _ := buildEngineAtPathWith(t, fw, writeCSV(t, t.TempDir(), csv), func(c *config.Config) {
		c.WarehouseIDKhimki = 666
		c.WarehouseNameMain = "Основной"
		c.WarehouseNameKhimki = "Химки"
		c.MarkingCodesPath = filepath.Join(t.TempDir(), "none.txt")
		c.OrdersFullRefresh = time.Hour
		c.OrdersLookbackDays = 14
		c.MarkedArticles = []string{"TS-0320", "TS-0542"}
		if mut != nil {
			mut(c)
		}
	})
	return e, fw
}

func runOnce(t *testing.T, e *Engine) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
}

func TestTwoWarehouses_SendsEachWarehouseItsOwnQuantity(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;10\n111;Химки;4\n222;Химки;7\n", nil)
	runOnce(t, e)
	if fw.stockAt(555, 100) != 10 || fw.stockAt(666, 100) != 4 || fw.stockAt(666, 200) != 7 {
		t.Fatalf("stocks: main/100=%d khim/100=%d khim/200=%d", fw.stockAt(555, 100), fw.stockAt(666, 100), fw.stockAt(666, 200))
	}
	if fw.stockAt(555, 200) != 0 {
		t.Errorf("222 must not be pushed to the main warehouse")
	}
	st := e.Status()
	if st.Counts.Total != 3 || st.Counts.Priority2 != 3 || len(st.Warehouses) != 2 {
		t.Fatalf("status = %+v", st)
	}
	for _, it := range e.Items() {
		if it.Warehouse == "" {
			t.Errorf("item %s has no warehouse", it.Barcode)
		}
	}
}

func TestTwoWarehouses_DuplicatesKeepSmallerPerWarehouse(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Химки;9\n111;Химки;3\n111;Основной;8\n111;Основной;12\n", nil)
	runOnce(t, e)
	if fw.stockAt(666, 100) != 3 || fw.stockAt(555, 100) != 8 {
		t.Fatalf("khim=%d main=%d, want 3 and 8", fw.stockAt(666, 100), fw.stockAt(555, 100))
	}
}

func TestTwoWarehouses_ActiveOrdersAreSubtractedPerWarehouse(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;10\n111;Химки;4\n", nil)
	fw.newOrders = []orderFixture{{id: 1, warehouseID: 555, chrtID: 100}, {id: 2, warehouseID: 666, chrtID: 100}, {id: 3, warehouseID: 666, chrtID: 100}}
	runOnce(t, e)
	if fw.stockAt(555, 100) != 9 || fw.stockAt(666, 100) != 2 {
		t.Fatalf("main=%d khim=%d, want 9 and 2", fw.stockAt(555, 100), fw.stockAt(666, 100))
	}
}

func TestOrders_ConfirmedCountCancelledDoNot_ReadInBatches(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;10\n", nil)
	fw.listedOrders = []orderFixture{{id: 11, warehouseID: 555, chrtID: 100}, {id: 12, warehouseID: 555, chrtID: 100}, {id: 13, warehouseID: 555, chrtID: 100}}
	fw.orderStatuses = map[int64][2]string{11: {"confirm", "waiting"}, 12: {"cancel", "canceled"}, 13: {"complete", "sold"}}
	runOnce(t, e)
	if fw.stockAt(555, 100) != 9 {
		t.Fatalf("stock = %d, want 10-1 (only the confirmed order is active)", fw.stockAt(555, 100))
	}
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if fw.statusCalls != 1 || len(fw.statusBatches[0]) != 3 {
		t.Fatalf("status calls = %d batches = %v, want a single batch of 3", fw.statusCalls, fw.statusBatches)
	}
}

func TestOrders_NotYetFetched_HoldsStockBackUntilTheyAre(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;10\n", nil)
	fw.newOrders = []orderFixture{{id: 1, warehouseID: 555, chrtID: 100}}
	fw.ordersFail = 500
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := e.RunOnce(ctx); err != nil && ctx.Err() == nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if puts, _, _ := fw.counts(); puts != 0 || fw.stockAt(555, 100) != 0 {
		t.Fatalf("puts=%d stock=%d: nothing may be sent before orders are known", puts, fw.stockAt(555, 100))
	}
	if halted, _ := e.Halted(); halted {
		t.Fatal("a transient orders outage must not halt the service")
	}
	if !e.logger.(*testLogger).contains("orders") {
		t.Error("the hold must be logged")
	}

	fw.mu.Lock()
	fw.ordersFail = 0
	fw.mu.Unlock()
	runOnce(t, e)
	if fw.stockAt(555, 100) != 9 {
		t.Fatalf("stock = %d, want 10-1 once orders are available", fw.stockAt(555, 100))
	}
}

func TestOrders_AfterFirstSuccess_FailureKeepsLastKnownOrders(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;10\n", nil)
	fw.newOrders = []orderFixture{{id: 1, warehouseID: 555, chrtID: 100}}
	runOnce(t, e)
	if fw.stockAt(555, 100) != 9 {
		t.Fatalf("stock = %d, want 9", fw.stockAt(555, 100))
	}
	fw.mu.Lock()
	fw.ordersFail = 500
	fw.mu.Unlock()
	os.WriteFile(e.cfg.StocksCSVPath, []byte(hdr+"111;Основной;20\n"), 0o644)
	runOnce(t, e)
	if fw.stockAt(555, 100) != 19 {
		t.Fatalf("stock = %d, want 20-1 using the last known order", fw.stockAt(555, 100))
	}
}

func TestOrders_MissingFileStillZeroesWithoutOrders(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;10\n", nil)
	runOnce(t, e)
	fw.mu.Lock()
	fw.ordersFail = 500
	fw.mu.Unlock()
	os.Remove(e.cfg.StocksCSVPath)
	runOnce(t, e)
	if fw.stockAt(555, 100) != 0 {
		t.Fatalf("stock = %d: zeroing must not wait for orders", fw.stockAt(555, 100))
	}
}

func TestOrders_Unauthorized_HaltsWithReason(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;10\n", nil)
	fw.ordersFail = 401
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	e.RunOnce(ctx)
	if halted, reason := e.Halted(); !halted || !strings.Contains(reason, "orders") {
		t.Fatalf("halted=%v reason=%q", halted, reason)
	}
}

func TestMarked_CappedByCodePool(t *testing.T) {
	dir := t.TempDir()
	codes := filepath.Join(dir, "codes.txt")
	// two codes for barcode 111 (GTIN14 = 0 + 111 padded... use 13-digit barcode)
	os.WriteFile(codes, []byte("01011122233344421abc\n01011122233344421def\n"), 0o644)
	e, fw := twoWH(t, hdr+"1112223334442;Основной;50\n222;Основной;50\n", func(c *config.Config) {
		c.MarkingCodesPath = codes
	})
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"1112223334442"}, vendorCode: "TS-0320"},
		{nmID: 2, chrtID: 200, skus: []string{"222"}, vendorCode: "PLAIN-1"},
	}
	runOnce(t, e)
	if fw.stockAt(555, 100) != 2 {
		t.Fatalf("marked stock = %d, want 2 (code pool)", fw.stockAt(555, 100))
	}
	if fw.stockAt(555, 200) != 50 {
		t.Fatalf("unmarked stock = %d, want 50", fw.stockAt(555, 200))
	}
}

func TestMarked_ArticleWithoutCodesIsZero(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;50\n", nil)
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}, vendorCode: "TS-0542"}}
	fw.setActualWH(555, 100, 50)
	runOnce(t, e)
	if fw.stockAt(555, 100) != 0 {
		t.Fatalf("stock = %d, want 0: no marking codes, orders cannot ship", fw.stockAt(555, 100))
	}
}

func TestCSV_UnknownWarehouseRowIsSkippedWithReason(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;5\n222;Нептун;9\n", nil)
	runOnce(t, e)
	if fw.stockAt(555, 100) != 5 {
		t.Fatal("known row must sync")
	}
	var found bool
	for _, s := range e.Status().CSVSkipped {
		if s.Line == 3 && strings.Contains(s.Reason, "склад") {
			found = true
		}
	}
	if !found {
		t.Fatalf("skipped = %+v, want line 3 with a warehouse reason", e.Status().CSVSkipped)
	}
	for _, it := range e.Items() {
		if it.Barcode == "222" {
			t.Fatal("row for an unknown warehouse must not be tracked")
		}
	}
}

func TestResolveWarehouses_ByNameWhenIDsNotConfigured(t *testing.T) {
	fw := newFakeWB()
	fw.warehouses = []whFixture{{id: 11, name: "Основной"}, {id: 22, name: "Химки"}}
	e, _ := buildEngineAtPathWith(t, fw, writeCSV(t, t.TempDir(), hdr), func(c *config.Config) {
		c.WarehouseID, c.WarehouseIDKhimki = 0, 0
	})
	if err := e.ResolveWarehouseID(context.Background()); err != nil {
		t.Fatal(err)
	}
	ws := e.Status().Warehouses
	if len(ws) != 2 || ws[0].ID != 11 || ws[1].ID != 22 || e.WarehouseID() != 11 {
		t.Fatalf("warehouses = %+v", ws)
	}
}

func TestResolveWarehouses_UnresolvedKhimkiIsDisabledNotFatal(t *testing.T) {
	fw := newFakeWB()
	fw.warehouses = []whFixture{{id: 777, name: "Единственный"}}
	e, _ := buildEngineAtPathWith(t, fw, writeCSV(t, t.TempDir(), hdr), func(c *config.Config) {
		c.WarehouseID, c.WarehouseIDKhimki = 0, 0
	})
	if err := e.ResolveWarehouseID(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ws := e.Status().Warehouses; len(ws) != 2 || ws[0].ID != 777 || ws[0].Disabled || !ws[1].Disabled {
		t.Fatalf("warehouses = %+v", ws)
	}
	if !e.logger.(*testLogger).contains("Химки") {
		t.Error("disabled warehouse must be logged")
	}
}

func TestTwoWarehouses_MissingFileZeroesBothWarehouses(t *testing.T) {
	e, fw := twoWH(t, hdr+"111;Основной;10\n111;Химки;4\n", nil)
	runOnce(t, e)
	if err := os.Remove(e.cfg.StocksCSVPath); err != nil {
		t.Fatal(err)
	}
	runOnce(t, e)
	if fw.stockAt(555, 100) != 0 || fw.stockAt(666, 100) != 0 {
		t.Fatalf("main=%d khim=%d, want both zeroed", fw.stockAt(555, 100), fw.stockAt(666, 100))
	}
}

func TestResolveWarehouses_ByNameMatchesWBFullNames(t *testing.T) {
	fw := newFakeWB()
	fw.warehouses = []whFixture{{id: 891995, name: "Склад Химки"}, {id: 743542, name: "Основной склад"}}
	e, _ := buildEngineAtPathWith(t, fw, writeCSV(t, t.TempDir(), hdr), func(c *config.Config) {
		c.WarehouseID, c.WarehouseIDKhimki = 0, 0
	})
	if err := e.ResolveWarehouseID(context.Background()); err != nil {
		t.Fatal(err)
	}
	ws := e.Status().Warehouses
	if len(ws) != 2 || ws[0].ID != 743542 || ws[1].ID != 891995 || ws[1].Disabled {
		t.Fatalf("warehouses = %+v", ws)
	}
}

func TestMarked_CodesForNonMarkedArticleAreIgnored(t *testing.T) {
	codes := filepath.Join(t.TempDir(), "codes.txt")
	// a code whose barcode belongs to an article that is NOT in MARKED_ARTICLES
	os.WriteFile(codes, []byte("01011122233344421abc\n"), 0o644)
	e, fw := twoWH(t, hdr+"1112223334442;Основной;50\n", func(c *config.Config) { c.MarkingCodesPath = codes })
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"1112223334442"}, vendorCode: "TS-0503"}}
	runOnce(t, e)
	if fw.stockAt(555, 100) != 50 {
		t.Fatalf("stock = %d, want 50: only MARKED_ARTICLES make a product marked", fw.stockAt(555, 100))
	}
}

func TestMarked_EveryBarcodeOfMarkedArticleNeedsItsOwnCode(t *testing.T) {
	codes := filepath.Join(t.TempDir(), "codes.txt")
	os.WriteFile(codes, []byte("01011122233344421abc\n"), 0o644) // code only for size 1
	e, fw := twoWH(t, hdr+"1112223334442;Основной;50\n2222222222222;Основной;40\n", func(c *config.Config) { c.MarkingCodesPath = codes })
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"1112223334442"}, vendorCode: "TS-0320"},
		{nmID: 1, chrtID: 101, skus: []string{"2222222222222"}, vendorCode: "TS-0320"},
	}
	runOnce(t, e)
	if fw.stockAt(555, 100) != 1 || fw.stockAt(555, 101) != 0 {
		t.Fatalf("size with code = %d (want 1), size without = %d (want 0)", fw.stockAt(555, 100), fw.stockAt(555, 101))
	}
}
