// Package config loads the service configuration from environment variables
// (conventionally populated from a .env file by the process launcher).
//
// Every address and secret the assignment requires to be "a setting, not a
// constant" lives here: API base URLs, the seller token, the warehouse id,
// and the CSV path. Nothing about a live WB account is hard-coded.
package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SyncMode selects how stock updates are sent to WB.
type SyncMode string

const (
	// SyncModeSingle sends one HTTP request per product, as the assignment
	// requires by default ("update each product with its own request").
	SyncModeSingle SyncMode = "single"
	// SyncModeBatch is the operator-triggered fallback described in the dev
	// plan (section 8): one PUT per batch, followed by a verification read
	// to recover per-item status.
	SyncModeBatch SyncMode = "batch"
)

// Config holds every tunable of the service. See .env.example for the list
// of environment variables and their defaults.
type Config struct {
	WBToken string

	ContentAPIBase     string
	MarketplaceAPIBase string
	CommonAPIBase      string

	// WarehouseID is the seller's FBS warehouse. Zero means "auto-detect":
	// the service will call GET /api/v3/warehouses at startup and use the
	// warehouse if there is exactly one, failing loudly otherwise.
	WarehouseID int64

	// WarehouseIDKhimki is the second FBS warehouse ("Khimki warehouse"); zero
	// means "find it by WarehouseNameKhimki in GET /api/v3/warehouses".
	WarehouseIDKhimki int64
	// WarehouseNameMain/Khimki are the names used in the CSV warehouse column.
	WarehouseNameMain   string
	WarehouseNameKhimki string

	// MarkedArticles are seller articles (vendorCode) of products that need
	// a Chestny Znak marking code per order; MarkingCodesPath is the file with the
	// available codes.
	MarkedArticles   []string
	MarkingCodesPath string

	// OrdersFullRefresh is how often the full order list + statuses are
	// re-read (new orders are read every tick); OrdersLookbackDays is the
	// window of that list (WB allows at most 30).
	OrdersFullRefresh  time.Duration
	OrdersLookbackDays int

	StocksCSVPath string

	HTTPAddr string

	StateFilePath string

	LogFilePath       string
	LogMaxSizeMB      int
	LogRetentionFiles int

	SyncInterval           time.Duration
	CatalogRefreshInterval time.Duration
	HTTPRequestTimeout     time.Duration

	SyncMode SyncMode

	// StartInFlight/MinInFlight/MaxInFlightCeiling bound the adaptive
	// concurrency controller (see internal/ratecontrol).
	StartInFlight      int
	MinInFlight        int
	MaxInFlightCeiling int

	// RateStartInterval/RateMinInterval/RateMaxInterval bound the learned
	// minimum spacing between request starts (see internal/ratecontrol):
	// WB limits request *rate*, not just concurrency.
	RateStartInterval time.Duration
	RateMinInterval   time.Duration
	RateMaxInterval   time.Duration

	// StocksReadBatchSize caps how many chrtIds go into one "read actual
	// stocks" request (reading is not restricted by the "one item, one
	// request" rule — see plan section 1/2).
	StocksReadBatchSize int

	// ContentPageSize caps how many cards are requested per content-api
	// page (API hard limit is 100).
	ContentPageSize int
}

// Lookup returns the raw value for an environment variable and whether it
// was set at all, matching the shape of os.LookupEnv so production code can
// pass that function directly while tests pass an in-memory map.
type Lookup func(key string) (string, bool)

// Load builds a Config from the given Lookup, applying defaults for
// anything not set and validating required/well-formed values.
func Load(getenv Lookup) (Config, error) {
	cfg := Config{
		ContentAPIBase:         "https://content-api.essentq.ru",
		MarketplaceAPIBase:     "https://marketplace-api.essentq.ru",
		CommonAPIBase:          "https://common-api.essentq.ru",
		WarehouseNameMain:      "Основной",
		WarehouseNameKhimki:    "Химки",
		MarkedArticles:         []string{"TS-0320", "TS-0542"},
		MarkingCodesPath:       "./коды_маркировки.txt",
		OrdersFullRefresh:      600 * time.Second,
		OrdersLookbackDays:     14,
		StocksCSVPath:          "./stocks.csv",
		HTTPAddr:               ":8080",
		StateFilePath:          "./data/state.json",
		LogFilePath:            "./data/wbstocks.log",
		LogMaxSizeMB:           50,
		LogRetentionFiles:      5,
		SyncInterval:           60 * time.Second,
		CatalogRefreshInterval: 10 * time.Minute,
		HTTPRequestTimeout:     15 * time.Second,
		SyncMode:               SyncModeSingle,
		StartInFlight:          2,
		MinInFlight:            1,
		MaxInFlightCeiling:     64,
		RateStartInterval:      1200 * time.Millisecond,
		RateMinInterval:        200 * time.Millisecond,
		RateMaxInterval:        10 * time.Second,
		StocksReadBatchSize:    1000,
		ContentPageSize:        100,
	}

	var errs []string
	requireString := func(key string) string {
		v, ok := getenv(key)
		if !ok || strings.TrimSpace(v) == "" {
			errs = append(errs, fmt.Sprintf("%s is required", key))
			return ""
		}
		return v
	}
	stringOr := func(key string, cur string) string {
		if v, ok := getenv(key); ok && strings.TrimSpace(v) != "" {
			return v
		}
		return cur
	}
	trimSlash := func(s string) string { return strings.TrimRight(s, "/") }
	intOr := func(key string, cur int) int {
		v, ok := getenv(key)
		if !ok || strings.TrimSpace(v) == "" {
			return cur
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: not an integer: %v", key, err))
			return cur
		}
		return n
	}
	durationSecondsOr := func(key string, cur time.Duration) time.Duration {
		v, ok := getenv(key)
		if !ok || strings.TrimSpace(v) == "" {
			return cur
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: not an integer number of seconds: %v", key, err))
			return cur
		}
		return time.Duration(n) * time.Second
	}

	durationMillisOr := func(key string, cur time.Duration) time.Duration {
		v, ok := getenv(key)
		if !ok || strings.TrimSpace(v) == "" {
			return cur
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Sprintf("%s: must be a positive integer number of milliseconds", key))
			return cur
		}
		return time.Duration(n) * time.Millisecond
	}

	cfg.WBToken = requireString("WB_TOKEN")

	if v, ok := getenv("WB_WAREHOUSE_ID"); ok && strings.TrimSpace(v) != "" {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			errs = append(errs, fmt.Sprintf("WB_WAREHOUSE_ID: not an integer: %v", err))
		} else {
			cfg.WarehouseID = n
		}
	}

	if v, ok := getenv("WB_WAREHOUSE_ID_KHIMKI"); ok && strings.TrimSpace(v) != "" {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			errs = append(errs, fmt.Sprintf("WB_WAREHOUSE_ID_KHIMKI: not an integer: %v", err))
		} else {
			cfg.WarehouseIDKhimki = n
		}
	}
	cfg.WarehouseNameMain = stringOr("WAREHOUSE_NAME_MAIN", cfg.WarehouseNameMain)
	cfg.WarehouseNameKhimki = stringOr("WAREHOUSE_NAME_KHIMKI", cfg.WarehouseNameKhimki)
	if v, ok := getenv("MARKED_ARTICLES"); ok {
		cfg.MarkedArticles = nil
		for _, a := range strings.Split(v, ",") {
			if a = strings.TrimSpace(a); a != "" {
				cfg.MarkedArticles = append(cfg.MarkedArticles, a)
			}
		}
	}
	cfg.MarkingCodesPath = stringOr("MARKING_CODES_PATH", cfg.MarkingCodesPath)
	cfg.OrdersFullRefresh = durationSecondsOr("ORDERS_FULL_REFRESH_SECONDS", cfg.OrdersFullRefresh)
	cfg.OrdersLookbackDays = intOr("ORDERS_LOOKBACK_DAYS", cfg.OrdersLookbackDays)
	if cfg.OrdersLookbackDays < 1 || cfg.OrdersLookbackDays > 30 {
		errs = append(errs, "ORDERS_LOOKBACK_DAYS: must be between 1 and 30 (WB limits the orders window to 30 days)")
	}

	cfg.ContentAPIBase = trimSlash(stringOr("WB_CONTENT_API_BASE", cfg.ContentAPIBase))
	cfg.MarketplaceAPIBase = trimSlash(stringOr("WB_MARKETPLACE_API_BASE", cfg.MarketplaceAPIBase))
	cfg.CommonAPIBase = trimSlash(stringOr("WB_COMMON_API_BASE", cfg.CommonAPIBase))

	cfg.StocksCSVPath = stringOr("STOCKS_CSV_PATH", cfg.StocksCSVPath)
	cfg.HTTPAddr = stringOr("HTTP_ADDR", cfg.HTTPAddr)
	cfg.StateFilePath = stringOr("STATE_FILE_PATH", cfg.StateFilePath)
	cfg.LogFilePath = stringOr("LOG_FILE_PATH", cfg.LogFilePath)

	cfg.LogMaxSizeMB = intOr("LOG_MAX_SIZE_MB", cfg.LogMaxSizeMB)
	cfg.LogRetentionFiles = intOr("LOG_RETENTION_FILES", cfg.LogRetentionFiles)

	cfg.SyncInterval = durationSecondsOr("SYNC_INTERVAL_SECONDS", cfg.SyncInterval)
	cfg.CatalogRefreshInterval = durationSecondsOr("CATALOG_REFRESH_INTERVAL_SECONDS", cfg.CatalogRefreshInterval)
	cfg.HTTPRequestTimeout = durationSecondsOr("HTTP_REQUEST_TIMEOUT_SECONDS", cfg.HTTPRequestTimeout)

	cfg.StartInFlight = intOr("START_IN_FLIGHT", cfg.StartInFlight)
	cfg.MinInFlight = intOr("MIN_IN_FLIGHT", cfg.MinInFlight)
	cfg.MaxInFlightCeiling = intOr("MAX_IN_FLIGHT_CEILING", cfg.MaxInFlightCeiling)
	cfg.RateStartInterval = durationMillisOr("RATE_START_INTERVAL_MS", cfg.RateStartInterval)
	cfg.RateMinInterval = durationMillisOr("RATE_MIN_INTERVAL_MS", cfg.RateMinInterval)
	cfg.RateMaxInterval = durationMillisOr("RATE_MAX_INTERVAL_MS", cfg.RateMaxInterval)
	cfg.StocksReadBatchSize = intOr("STOCKS_READ_BATCH_SIZE", cfg.StocksReadBatchSize)
	cfg.ContentPageSize = intOr("CONTENT_PAGE_SIZE", cfg.ContentPageSize)

	if v, ok := getenv("SYNC_MODE"); ok && strings.TrimSpace(v) != "" {
		switch SyncMode(strings.TrimSpace(v)) {
		case SyncModeSingle, SyncModeBatch:
			cfg.SyncMode = SyncMode(strings.TrimSpace(v))
		default:
			errs = append(errs, fmt.Sprintf("SYNC_MODE: must be %q or %q, got %q", SyncModeSingle, SyncModeBatch, v))
		}
	}

	if cfg.ContentPageSize > 100 {
		errs = append(errs, "CONTENT_PAGE_SIZE: WB content-api caps cards list pages at 100")
	}
	if cfg.ContentPageSize <= 0 {
		errs = append(errs, "CONTENT_PAGE_SIZE: must be positive")
	}
	if cfg.StocksReadBatchSize <= 0 {
		errs = append(errs, "STOCKS_READ_BATCH_SIZE: must be positive")
	}
	if cfg.RateMinInterval > cfg.RateMaxInterval {
		errs = append(errs, "RATE_MIN_INTERVAL_MS: must be <= RATE_MAX_INTERVAL_MS")
	}
	if cfg.MinInFlight <= 0 {
		errs = append(errs, "MIN_IN_FLIGHT: must be positive")
	}
	if cfg.MaxInFlightCeiling < cfg.MinInFlight {
		errs = append(errs, "MAX_IN_FLIGHT_CEILING: must be >= MIN_IN_FLIGHT")
	}
	if cfg.StartInFlight < cfg.MinInFlight || cfg.StartInFlight > cfg.MaxInFlightCeiling {
		errs = append(errs, "START_IN_FLIGHT: must be within [MIN_IN_FLIGHT, MAX_IN_FLIGHT_CEILING]")
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return cfg, nil
}
