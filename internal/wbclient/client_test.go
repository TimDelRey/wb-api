package wbclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordingLogger struct {
	mu        sync.Mutex
	exchanges []Exchange
}

func (l *recordingLogger) LogExchange(ex Exchange) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.exchanges = append(l.exchanges, ex)
}

func (l *recordingLogger) all() []Exchange {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Exchange, len(l.exchanges))
	copy(out, l.exchanges)
	return out
}

func newTestClient(t *testing.T, mux *http.ServeMux) (*Client, *recordingLogger, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	logger := &recordingLogger{}
	c := New(Config{
		Token:              "super-secret-token",
		ContentAPIBase:     srv.URL,
		MarketplaceAPIBase: srv.URL,
		CommonAPIBase:      srv.URL,
		HTTPClient:         srv.Client(),
		RequestTimeout:     5 * time.Second,
		Logger:             logger,
	})
	return c, logger, srv
}

func TestPing_Success(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"TS":"now","Status":"OK"}`))
	})
	c, _, _ := newTestClient(t, mux)

	res := c.PingCommon(context.Background())
	if res.Class != ClassSuccess {
		t.Fatalf("got %+v, want success", res)
	}
}

func TestPing_AuthFailure_IsFatal(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	c, _, _ := newTestClient(t, mux)

	res := c.PingContent(context.Background())
	if res.Class != ClassFatal || res.HTTPStatus != 401 {
		t.Fatalf("got %+v, want fatal/401", res)
	}
}

func TestAllRequests_SendBearerToken(t *testing.T) {
	var gotAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	})
	c, _, _ := newTestClient(t, mux)
	c.PingMarketplace(context.Background())

	if gotAuth != "Bearer super-secret-token" {
		t.Fatalf("Authorization header = %q", gotAuth)
	}
}

func TestLogging_NeverContainsRawToken(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	c, logger, _ := newTestClient(t, mux)
	c.PingCommon(context.Background())

	for _, ex := range logger.all() {
		if strings.Contains(ex.RequestHeaders, "super-secret-token") {
			t.Fatalf("logged exchange leaked the raw token: %+v", ex)
		}
	}
}

func TestGetWarehouses_ParsesList(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/warehouses", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 123, "name": "Основной склад"},
		})
	})
	c, _, _ := newTestClient(t, mux)

	whs, res, err := c.GetWarehouses(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassSuccess {
		t.Fatalf("got %+v", res)
	}
	if len(whs) != 1 || whs[0].ID != 123 || whs[0].Name != "Основной склад" {
		t.Fatalf("got %+v", whs)
	}
}

func TestGetCardsPage_BuildsRequestAndParsesSizesChrtID(t *testing.T) {
	var gotBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/content/v2/get/cards/list", func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(map[string]any{
			"cards": []map[string]any{
				{
					"nmID": 777,
					"sizes": []map[string]any{
						{"chrtID": 999, "skus": []string{"barcode-a", "barcode-b"}},
					},
				},
			},
			"cursor": map[string]any{"total": 1, "updatedAt": "2026-01-01T00:00:00Z", "nmID": 777},
		})
	})
	c, _, _ := newTestClient(t, mux)

	page, res, err := c.GetCardsPage(context.Background(), Cursor{Limit: 100}, -1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassSuccess {
		t.Fatalf("got %+v", res)
	}
	if len(page.Cards) != 1 || len(page.Cards[0].Sizes) != 1 {
		t.Fatalf("got %+v", page)
	}
	sz := page.Cards[0].Sizes[0]
	if sz.ChrtID != 999 || len(sz.Skus) != 2 || sz.Skus[0] != "barcode-a" {
		t.Fatalf("got %+v", sz)
	}
	if page.Cursor.Total != 1 || page.Cursor.NmID != 777 {
		t.Fatalf("cursor not parsed: %+v", page.Cursor)
	}

	settings, ok := gotBody["settings"].(map[string]any)
	if !ok {
		t.Fatalf("request missing settings: %+v", gotBody)
	}
	cursor, ok := settings["cursor"].(map[string]any)
	if !ok || cursor["limit"].(float64) != 100 {
		t.Fatalf("request cursor wrong: %+v", settings)
	}
}

func TestGetStocks_SendsChrtIDsAndParsesAmounts(t *testing.T) {
	var gotBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/stocks/555", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(map[string]any{
			"stocks": []map[string]any{
				{"chrtId": 111, "amount": 7},
				{"chrtId": 222, "amount": 0},
			},
		})
	})
	c, _, _ := newTestClient(t, mux)

	actual, res, err := c.GetStocks(context.Background(), 555, []int64{111, 222})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassSuccess {
		t.Fatalf("got %+v", res)
	}
	if actual[111] != 7 || actual[222] != 0 {
		t.Fatalf("got %+v", actual)
	}

	ids, ok := gotBody["chrtIds"].([]any)
	if !ok || len(ids) != 2 {
		t.Fatalf("request body wrong: %+v", gotBody)
	}
}

func TestPutStock_SingleItem_SendsExactlyOneElementArray(t *testing.T) {
	var gotBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/stocks/555", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("method = %s, want PUT", r.Method)
		}
		json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusNoContent)
	})
	c, _, _ := newTestClient(t, mux)

	res := c.PutStock(context.Background(), 555, 111, 42)
	if res.Class != ClassSuccess || res.HTTPStatus != 204 {
		t.Fatalf("got %+v", res)
	}

	stocks, ok := gotBody["stocks"].([]any)
	if !ok || len(stocks) != 1 {
		t.Fatalf("expected exactly one item in the update body, got %+v", gotBody)
	}
	item := stocks[0].(map[string]any)
	if int64(item["chrtId"].(float64)) != 111 || int64(item["amount"].(float64)) != 42 {
		t.Fatalf("unexpected item: %+v", item)
	}
}

func TestPutStocksBatch_SendsAllItemsInOneRequest(t *testing.T) {
	var gotBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/stocks/555", func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	})
	c, _, _ := newTestClient(t, mux)

	res := c.PutStocksBatch(context.Background(), 555, []StockUpdate{
		{ChrtID: 1, Amount: 10},
		{ChrtID: 2, Amount: 20},
	})
	if res.Class != ClassSuccess {
		t.Fatalf("got %+v", res)
	}
	stocks := gotBody["stocks"].([]any)
	if len(stocks) != 2 {
		t.Fatalf("expected 2 items, got %+v", gotBody)
	}
}

func TestPutStock_RetryableStatus_ParsesRetryAfterHeader(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/stocks/555", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Ratelimit-Retry", "3")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	c, _, _ := newTestClient(t, mux)

	res := c.PutStock(context.Background(), 555, 111, 42)
	if res.Class != ClassRetry {
		t.Fatalf("got %+v, want retry", res)
	}
	if res.RetryAfter != 3*time.Second {
		t.Fatalf("RetryAfter = %v, want 3s", res.RetryAfter)
	}
}

func TestPutStock_BusinessError_IsAttention(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/stocks/555", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"message":"size not found"}`))
	})
	c, _, _ := newTestClient(t, mux)

	res := c.PutStock(context.Background(), 555, 111, 42)
	if res.Class != ClassAttention {
		t.Fatalf("got %+v, want attention", res)
	}
	if res.Message == "" {
		t.Fatal("expected a human-readable message to surface on the status page")
	}
}
