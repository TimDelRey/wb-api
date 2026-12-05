package config

import (
	"strings"
	"testing"
	"time"
)

func minimalEnv() map[string]string {
	return map[string]string{
		"WB_TOKEN":        "test-token",
		"WB_WAREHOUSE_ID": "12345",
	}
}

func lookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestLoad_MinimalEnv_FillsDefaults(t *testing.T) {
	cfg, err := Load(lookup(minimalEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.WBToken != "test-token" {
		t.Errorf("WBToken = %q, want %q", cfg.WBToken, "test-token")
	}
	if cfg.WarehouseID != 12345 {
		t.Errorf("WarehouseID = %d, want 12345", cfg.WarehouseID)
	}
	// Default test-circuit addresses from the assignment, not production.
	if !strings.Contains(cfg.ContentAPIBase, "essentq.ru") {
		t.Errorf("ContentAPIBase default = %q, want essentq.ru host", cfg.ContentAPIBase)
	}
	if !strings.Contains(cfg.MarketplaceAPIBase, "essentq.ru") {
		t.Errorf("MarketplaceAPIBase default = %q, want essentq.ru host", cfg.MarketplaceAPIBase)
	}
	if !strings.Contains(cfg.CommonAPIBase, "essentq.ru") {
		t.Errorf("CommonAPIBase default = %q, want essentq.ru host", cfg.CommonAPIBase)
	}
	if cfg.StocksCSVPath == "" {
		t.Error("StocksCSVPath default must not be empty")
	}
	if cfg.SyncInterval != 60*time.Second {
		t.Errorf("SyncInterval = %v, want 60s", cfg.SyncInterval)
	}
	if cfg.SyncMode != SyncModeSingle {
		t.Errorf("SyncMode = %q, want %q (per-item must be the default)", cfg.SyncMode, SyncModeSingle)
	}
	if cfg.StartInFlight < 1 || cfg.StartInFlight > cfg.MaxInFlightCeiling {
		t.Errorf("StartInFlight=%d out of [1, %d]", cfg.StartInFlight, cfg.MaxInFlightCeiling)
	}
	if cfg.StocksReadBatchSize <= 0 {
		t.Error("StocksReadBatchSize must default to a positive value")
	}
	if cfg.ContentPageSize <= 0 || cfg.ContentPageSize > 100 {
		t.Errorf("ContentPageSize=%d must be in (0,100]", cfg.ContentPageSize)
	}
}

func TestLoad_MissingToken_Errors(t *testing.T) {
	env := minimalEnv()
	delete(env, "WB_TOKEN")
	_, err := Load(lookup(env))
	if err == nil {
		t.Fatal("expected error for missing WB_TOKEN, got nil")
	}
}

func TestLoad_WarehouseIDZeroMeansAutoDetect(t *testing.T) {
	env := minimalEnv()
	delete(env, "WB_WAREHOUSE_ID")
	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.WarehouseID != 0 {
		t.Errorf("WarehouseID = %d, want 0 (auto-detect)", cfg.WarehouseID)
	}
}

func TestLoad_InvalidWarehouseID_Errors(t *testing.T) {
	env := minimalEnv()
	env["WB_WAREHOUSE_ID"] = "not-a-number"
	_, err := Load(lookup(env))
	if err == nil {
		t.Fatal("expected error for non-numeric WB_WAREHOUSE_ID")
	}
}

func TestLoad_OverridesApplied(t *testing.T) {
	env := minimalEnv()
	env["WB_CONTENT_API_BASE"] = "https://content-api.example.test"
	env["STOCKS_CSV_PATH"] = "/tmp/custom.csv"
	env["SYNC_INTERVAL_SECONDS"] = "5"
	env["SYNC_MODE"] = "batch"
	env["HTTP_ADDR"] = ":9999"

	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ContentAPIBase != "https://content-api.example.test" {
		t.Errorf("ContentAPIBase = %q, want override", cfg.ContentAPIBase)
	}
	if cfg.StocksCSVPath != "/tmp/custom.csv" {
		t.Errorf("StocksCSVPath = %q, want override", cfg.StocksCSVPath)
	}
	if cfg.SyncInterval != 5*time.Second {
		t.Errorf("SyncInterval = %v, want 5s", cfg.SyncInterval)
	}
	if cfg.SyncMode != SyncModeBatch {
		t.Errorf("SyncMode = %q, want batch", cfg.SyncMode)
	}
	if cfg.HTTPAddr != ":9999" {
		t.Errorf("HTTPAddr = %q, want :9999", cfg.HTTPAddr)
	}
}

func TestLoad_InvalidSyncMode_Errors(t *testing.T) {
	env := minimalEnv()
	env["SYNC_MODE"] = "parallel-everything"
	_, err := Load(lookup(env))
	if err == nil {
		t.Fatal("expected error for invalid SYNC_MODE")
	}
}

func TestLoad_TrimsTrailingSlashFromBaseURLs(t *testing.T) {
	env := minimalEnv()
	env["WB_CONTENT_API_BASE"] = "https://content-api.example.test/"
	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ContentAPIBase != "https://content-api.example.test" {
		t.Errorf("ContentAPIBase = %q, want trailing slash trimmed", cfg.ContentAPIBase)
	}
}

func TestLoad_RatePacingDefaultsAndOverrides(t *testing.T) {
	cfg, err := Load(lookup(minimalEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RateStartInterval != 1200*time.Millisecond || cfg.RateMinInterval != 200*time.Millisecond || cfg.RateMaxInterval != 10*time.Second {
		t.Errorf("defaults = %v/%v/%v", cfg.RateStartInterval, cfg.RateMinInterval, cfg.RateMaxInterval)
	}

	env := minimalEnv()
	env["RATE_START_INTERVAL_MS"] = "500"
	env["RATE_MIN_INTERVAL_MS"] = "100"
	env["RATE_MAX_INTERVAL_MS"] = "4000"
	cfg, err = Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RateStartInterval != 500*time.Millisecond || cfg.RateMinInterval != 100*time.Millisecond || cfg.RateMaxInterval != 4*time.Second {
		t.Errorf("overrides = %v/%v/%v", cfg.RateStartInterval, cfg.RateMinInterval, cfg.RateMaxInterval)
	}
}

func TestLoad_RatePacingInconsistentBounds_Errors(t *testing.T) {
	env := minimalEnv()
	env["RATE_MIN_INTERVAL_MS"] = "3000"
	env["RATE_MAX_INTERVAL_MS"] = "1000"
	if _, err := Load(lookup(env)); err == nil {
		t.Fatal("want error when RATE_MIN_INTERVAL_MS > RATE_MAX_INTERVAL_MS")
	}
}

func TestLoad_SecondWarehouseAndNewDefaults(t *testing.T) {
	env := minimalEnv()
	env["WB_WAREHOUSE_ID_KHIMKI"] = "777"
	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WarehouseID != 12345 || cfg.WarehouseIDKhimki != 777 {
		t.Errorf("ids = %d, %d", cfg.WarehouseID, cfg.WarehouseIDKhimki)
	}
	if cfg.WarehouseNameMain != "Основной" || cfg.WarehouseNameKhimki != "Химки" {
		t.Errorf("names = %q, %q", cfg.WarehouseNameMain, cfg.WarehouseNameKhimki)
	}
	if len(cfg.MarkedArticles) != 2 || cfg.MarkedArticles[0] != "TS-0320" || cfg.MarkedArticles[1] != "TS-0542" {
		t.Errorf("MarkedArticles = %v", cfg.MarkedArticles)
	}
	if cfg.MarkingCodesPath != "./коды_маркировки.txt" {
		t.Errorf("MarkingCodesPath = %q", cfg.MarkingCodesPath)
	}
	if cfg.OrdersFullRefresh != 600*time.Second || cfg.OrdersLookbackDays != 14 {
		t.Errorf("orders = %v, %d", cfg.OrdersFullRefresh, cfg.OrdersLookbackDays)
	}
}

func TestLoad_SecondWarehouseOverrides(t *testing.T) {
	env := minimalEnv()
	env["WAREHOUSE_NAME_KHIMKI"] = "Химки-2"
	env["MARKED_ARTICLES"] = " A-1 , B-2 ,"
	env["ORDERS_LOOKBACK_DAYS"] = "7"
	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WarehouseNameKhimki != "Химки-2" || len(cfg.MarkedArticles) != 2 || cfg.MarkedArticles[1] != "B-2" || cfg.OrdersLookbackDays != 7 {
		t.Errorf("cfg = %+v", cfg)
	}
}

func TestLoad_BadSecondWarehouseAndLookback(t *testing.T) {
	env := minimalEnv()
	env["WB_WAREHOUSE_ID_KHIMKI"] = "x"
	env["ORDERS_LOOKBACK_DAYS"] = "31"
	_, err := Load(lookup(env))
	if err == nil || !strings.Contains(err.Error(), "WB_WAREHOUSE_ID_KHIMKI") || !strings.Contains(err.Error(), "ORDERS_LOOKBACK_DAYS") {
		t.Fatalf("err = %v", err)
	}
}
