// Package wbclient is the HTTP client for the three Wildberries seller API
// groups used by this service: content (product catalog), marketplace
// (warehouse stocks), and common (health/ping). Every request and response
// is handed to a Logger in full, with the token masked, per the assignment's
// requirement for a detailed log of every full request and response.
package wbclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Exchange is one logged request/response pair, token already masked.
type Exchange struct {
	Time            time.Time
	Method          string
	URL             string
	RequestHeaders  string
	RequestBody     string
	StatusCode      int
	ResponseHeaders string
	ResponseBody    string
	Err             string
	Duration        time.Duration
}

// Logger receives every exchange. Implementations must not block the
// caller for long; internal/applog's implementation writes to a rotating
// file.
type Logger interface {
	LogExchange(Exchange)
}

type nopLogger struct{}

func (nopLogger) LogExchange(Exchange) {}

// Config configures a Client. HTTPClient and Logger may be left nil to get
// sane defaults (http.DefaultClient-like client, no-op logger) — tests
// override both.
type Config struct {
	Token              string
	ContentAPIBase     string
	MarketplaceAPIBase string
	CommonAPIBase      string
	HTTPClient         *http.Client
	RequestTimeout     time.Duration
	Logger             Logger
}

// Client talks to the three WB API groups.
type Client struct {
	token              string
	contentAPIBase     string
	marketplaceAPIBase string
	commonAPIBase      string
	httpClient         *http.Client
	timeout            time.Duration
	logger             Logger
}

// New builds a Client from Config.
func New(cfg Config) *Client {
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = nopLogger{}
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		token:              cfg.Token,
		contentAPIBase:     cfg.ContentAPIBase,
		marketplaceAPIBase: cfg.MarketplaceAPIBase,
		commonAPIBase:      cfg.CommonAPIBase,
		httpClient:         hc,
		timeout:            timeout,
		logger:             logger,
	}
}

// Response is the outcome of a single HTTP call, already classified.
type Response struct {
	HTTPStatus int
	Class      Classification
	RetryAfter time.Duration // best-effort, 0 if none of the known headers were present
	Message    string        // short, human-readable; surfaced on the status page for attention items
}

// do performs one request, logs it (token masked) and classifies the
// response. body may be nil for GET-with-no-body calls (e.g. ping).
func (c *Client) do(ctx context.Context, method, url string, body any) (Response, []byte, error) {
	var reqBody []byte
	var err error
	if body != nil {
		reqBody, err = json.Marshal(body)
		if err != nil {
			return Response{}, nil, fmt.Errorf("wbclient: encode request: %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(reqBody))
	if err != nil {
		return Response{}, nil, fmt.Errorf("wbclient: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	duration := time.Since(start)

	ex := Exchange{
		Time:           start,
		Method:         method,
		URL:            url,
		RequestHeaders: maskToken(headersString(req.Header), c.token),
		RequestBody:    string(reqBody),
		Duration:       duration,
	}
	if err != nil {
		ex.Err = err.Error()
		c.logger.LogExchange(ex)
		return Response{HTTPStatus: 0, Class: ClassRetry, Message: err.Error()}, nil, nil
	}
	defer resp.Body.Close()

	respBody, readErr := io.ReadAll(resp.Body)
	ex.StatusCode = resp.StatusCode
	ex.ResponseHeaders = headersString(resp.Header)
	ex.ResponseBody = maskToken(string(respBody), c.token)
	if readErr != nil {
		ex.Err = readErr.Error()
	}
	c.logger.LogExchange(ex)

	class := Classify(resp.StatusCode)
	out := Response{HTTPStatus: resp.StatusCode, Class: class}
	out.RetryAfter = parseRetryAfter(resp.Header)
	if class == ClassAttention || class == ClassFatal {
		out.Message = extractMessage(respBody)
	}
	return out, respBody, nil
}

func headersString(h http.Header) string {
	var b strings.Builder
	for k, vs := range h {
		for _, v := range vs {
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		}
	}
	return b.String()
}

func maskToken(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "***MASKED***")
}

func parseRetryAfter(h http.Header) time.Duration {
	for _, key := range []string{"Retry-After", "X-Ratelimit-Retry", "X-Ratelimit-Reset"} {
		if v := h.Get(key); v != "" {
			if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs >= 0 {
				return time.Duration(secs) * time.Second
			}
		}
	}
	return 0
}

func extractMessage(body []byte) string {
	var generic struct {
		Message string   `json:"message"`
		Error   string   `json:"error"`
		Errors  []string `json:"errors"`
	}
	if json.Unmarshal(body, &generic) == nil {
		if generic.Message != "" {
			return generic.Message
		}
		if generic.Error != "" {
			return generic.Error
		}
		if len(generic.Errors) > 0 {
			return strings.Join(generic.Errors, "; ")
		}
	}
	trimmed := strings.TrimSpace(string(body))
	if len(trimmed) > 300 {
		trimmed = trimmed[:300] + "..."
	}
	return trimmed
}

// --- common API ---

// PingCommon, PingContent and PingMarketplace hit each API group's health
// endpoint. Used by the self-check the assignment requires
// before accepting a submission.
func (c *Client) PingCommon(ctx context.Context) Response {
	res, _, _ := c.do(ctx, http.MethodGet, c.commonAPIBase+"/ping", nil)
	return res
}

func (c *Client) PingContent(ctx context.Context) Response {
	res, _, _ := c.do(ctx, http.MethodGet, c.contentAPIBase+"/ping", nil)
	return res
}

func (c *Client) PingMarketplace(ctx context.Context) Response {
	res, _, _ := c.do(ctx, http.MethodGet, c.marketplaceAPIBase+"/ping", nil)
	return res
}

// --- marketplace API: warehouses & stocks ---

// Warehouse is one seller FBS warehouse.
type Warehouse struct {
	ID   int64
	Name string
}

// GetWarehouses lists the seller's warehouses, used for self-check and for
// auto-detecting WarehouseID when it is not configured.
func (c *Client) GetWarehouses(ctx context.Context) ([]Warehouse, Response, error) {
	res, body, err := c.do(ctx, http.MethodGet, c.marketplaceAPIBase+"/api/v3/warehouses", nil)
	if err != nil {
		return nil, res, err
	}
	if res.Class != ClassSuccess {
		return nil, res, nil
	}
	var raw []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, res, fmt.Errorf("wbclient: decode warehouses: %w", err)
	}
	out := make([]Warehouse, 0, len(raw))
	for _, w := range raw {
		out = append(out, Warehouse{ID: w.ID, Name: w.Name})
	}
	return out, res, nil
}

// GetStocks reads WB's actual stock for the given chrtIDs at warehouseID.
// Reading is not subject to the "one item per request" rule (plan section
// 1/2): the caller batches many chrtIDs per call.
func (c *Client) GetStocks(ctx context.Context, warehouseID int64, chrtIDs []int64) (map[int64]int64, Response, error) {
	url := fmt.Sprintf("%s/api/v3/stocks/%d", c.marketplaceAPIBase, warehouseID)
	body := map[string]any{"chrtIds": chrtIDs}
	res, respBody, err := c.do(ctx, http.MethodPost, url, body)
	if err != nil {
		return nil, res, err
	}
	if res.Class != ClassSuccess {
		return nil, res, nil
	}
	var parsed struct {
		Stocks []struct {
			ChrtID int64 `json:"chrtId"`
			Amount int64 `json:"amount"`
		} `json:"stocks"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, res, fmt.Errorf("wbclient: decode stocks: %w", err)
	}
	out := make(map[int64]int64, len(parsed.Stocks))
	for _, s := range parsed.Stocks {
		out[s.ChrtID] = s.Amount
	}
	return out, res, nil
}

// StockUpdate is one line of a (batch) stock update.
type StockUpdate struct {
	ChrtID int64
	Amount int64
}

// PutStock sends exactly one product's quantity in its own request, as the
// assignment's default per-item mode requires.
func (c *Client) PutStock(ctx context.Context, warehouseID, chrtID, amount int64) Response {
	return c.PutStocksBatch(ctx, warehouseID, []StockUpdate{{ChrtID: chrtID, Amount: amount}})
}

// PutStocksBatch sends up to 1000 updates in one request — the reserve
// batch mode described in plan section 8, toggled manually in the UI.
func (c *Client) PutStocksBatch(ctx context.Context, warehouseID int64, updates []StockUpdate) Response {
	url := fmt.Sprintf("%s/api/v3/stocks/%d", c.marketplaceAPIBase, warehouseID)
	stocks := make([]map[string]any, 0, len(updates))
	for _, u := range updates {
		stocks = append(stocks, map[string]any{"chrtId": u.ChrtID, "amount": u.Amount})
	}
	body := map[string]any{"stocks": stocks}
	res, _, _ := c.do(ctx, http.MethodPut, url, body)
	return res
}

// --- content API: product catalog (barcode -> chrtId resolution) ---

// Cursor paginates content-api's cards list.
type Cursor struct {
	Limit     int
	UpdatedAt string
	NmID      int64
}

// CardSize is one sellable size/variant of a card: the chrtId WB assigns it
// and every barcode ("sku") sold under that size.
type CardSize struct {
	ChrtID int64
	Skus   []string
}

// Card is one product card.
type Card struct {
	NmID       int64
	VendorCode string // seller article, e.g. "TS-0320"
	Sizes      []CardSize
}

// CardsPage is one page of GetCardsPage, with the cursor to request the
// next one.
type CardsPage struct {
	Cards  []Card
	Cursor struct {
		Total     int
		UpdatedAt string
		NmID      int64
	}
}

// GetCardsPage fetches one page (max 100, enforced by the caller/config) of
// the seller's product cards. withPhoto mirrors the WB filter (-1 = all
// cards, with or without photos); pass -1 unless a narrower filter is
// needed.
func (c *Client) GetCardsPage(ctx context.Context, cursor Cursor, withPhoto int) (CardsPage, Response, error) {
	url := c.contentAPIBase + "/content/v2/get/cards/list"
	cursorBody := map[string]any{"limit": cursor.Limit}
	if cursor.UpdatedAt != "" {
		cursorBody["updatedAt"] = cursor.UpdatedAt
		cursorBody["nmID"] = cursor.NmID
	}
	body := map[string]any{
		"settings": map[string]any{
			"cursor": cursorBody,
			"filter": map[string]any{"withPhoto": withPhoto},
		},
	}
	res, respBody, err := c.do(ctx, http.MethodPost, url, body)
	if err != nil {
		return CardsPage{}, res, err
	}
	if res.Class != ClassSuccess {
		return CardsPage{}, res, nil
	}

	var parsed struct {
		Cards []struct {
			NmID       int64  `json:"nmID"`
			VendorCode string `json:"vendorCode"`
			Sizes      []struct {
				ChrtID int64    `json:"chrtID"`
				Skus   []string `json:"skus"`
			} `json:"sizes"`
		} `json:"cards"`
		Cursor struct {
			Total     int    `json:"total"`
			UpdatedAt string `json:"updatedAt"`
			NmID      int64  `json:"nmID"`
		} `json:"cursor"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return CardsPage{}, res, fmt.Errorf("wbclient: decode cards list: %w", err)
	}

	page := CardsPage{}
	for _, pc := range parsed.Cards {
		card := Card{NmID: pc.NmID, VendorCode: pc.VendorCode}
		for _, ps := range pc.Sizes {
			card.Sizes = append(card.Sizes, CardSize{ChrtID: ps.ChrtID, Skus: ps.Skus})
		}
		page.Cards = append(page.Cards, card)
	}
	page.Cursor.Total = parsed.Cursor.Total
	page.Cursor.UpdatedAt = parsed.Cursor.UpdatedAt
	page.Cursor.NmID = parsed.Cursor.NmID
	return page, res, nil
}

// --- marketplace API: FBS orders (assignments) ---

// Order is the part of an FBS assignment the stock calculation needs.
type Order struct {
	ID          int64
	WarehouseID int64
	ChrtID      int64
}

// OrdersPage is one page of GetOrders; Next is the cursor for the following page.
type OrdersPage struct {
	Orders []Order
	Next   int64
}

// OrderStatus is the seller-side and WB-side status of one order.
type OrderStatus struct {
	ID             int64
	SupplierStatus string // new, confirm, complete, cancel, ...
	WBStatus       string
}

type rawOrder struct {
	ID          int64 `json:"id"`
	WarehouseID int64 `json:"warehouseId"`
	ChrtID      int64 `json:"chrtId"`
}

func toOrders(raw []rawOrder) []Order {
	out := make([]Order, 0, len(raw))
	for _, o := range raw {
		out = append(out, Order{ID: o.ID, WarehouseID: o.WarehouseID, ChrtID: o.ChrtID})
	}
	return out
}

// GetNewOrders returns every new (not yet confirmed) assignment in one request.
func (c *Client) GetNewOrders(ctx context.Context) ([]Order, Response, error) {
	res, body, err := c.do(ctx, http.MethodGet, c.marketplaceAPIBase+"/api/v3/orders/new", nil)
	if err != nil || res.Class != ClassSuccess {
		return nil, res, err
	}
	var parsed struct {
		Orders []rawOrder `json:"orders"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, res, fmt.Errorf("wbclient: decode new orders: %w", err)
	}
	return toOrders(parsed.Orders), res, nil
}

// GetOrders lists assignments created in [from, to] (WB allows at most 30
// days), up to limit (max 1000) per page, paginated by next (start with 0).
func (c *Client) GetOrders(ctx context.Context, next int64, from, to time.Time, limit int) (OrdersPage, Response, error) {
	url := fmt.Sprintf("%s/api/v3/orders?limit=%d&next=%d&dateFrom=%d&dateTo=%d",
		c.marketplaceAPIBase, limit, next, from.Unix(), to.Unix())
	res, body, err := c.do(ctx, http.MethodGet, url, nil)
	if err != nil || res.Class != ClassSuccess {
		return OrdersPage{}, res, err
	}
	var parsed struct {
		Next   int64      `json:"next"`
		Orders []rawOrder `json:"orders"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return OrdersPage{}, res, fmt.Errorf("wbclient: decode orders: %w", err)
	}
	return OrdersPage{Orders: toOrders(parsed.Orders), Next: parsed.Next}, res, nil
}

// GetOrderStatuses returns the statuses of up to 1000 orders in one request.
func (c *Client) GetOrderStatuses(ctx context.Context, ids []int64) ([]OrderStatus, Response, error) {
	res, body, err := c.do(ctx, http.MethodPost, c.marketplaceAPIBase+"/api/v3/orders/status", map[string]any{"orders": ids})
	if err != nil || res.Class != ClassSuccess {
		return nil, res, err
	}
	var parsed struct {
		Orders []struct {
			ID             int64  `json:"id"`
			SupplierStatus string `json:"supplierStatus"`
			WBStatus       string `json:"wbStatus"`
		} `json:"orders"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, res, fmt.Errorf("wbclient: decode order statuses: %w", err)
	}
	out := make([]OrderStatus, 0, len(parsed.Orders))
	for _, o := range parsed.Orders {
		out = append(out, OrderStatus{ID: o.ID, SupplierStatus: o.SupplierStatus, WBStatus: o.WBStatus})
	}
	return out, res, nil
}
