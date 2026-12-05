package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wbstocks/internal/config"
	"wbstocks/internal/queue"
	"wbstocks/internal/syncengine"
)

type fakeProvider struct {
	status       syncengine.Status
	items        []queue.Item
	selfCheck    []syncengine.CheckResult
	setModeCalls []config.SyncMode
	setModeErr   error
}

func (f *fakeProvider) Status() syncengine.Status                              { return f.status }
func (f *fakeProvider) Items() []queue.Item                                    { return f.items }
func (f *fakeProvider) SelfCheck(ctx context.Context) []syncengine.CheckResult { return f.selfCheck }
func (f *fakeProvider) SetSyncMode(mode config.SyncMode) error {
	f.setModeCalls = append(f.setModeCalls, mode)
	return f.setModeErr
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func postForm(t *testing.T, h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStatusPage_ShowsSummaryAndTabs(t *testing.T) {
	p := &fakeProvider{status: syncengine.Status{
		SyncMode:          config.SyncModeSingle,
		ConcurrencyLimit:  4,
		AchievedPerMinute: 12,
		LastTickAt:        time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Counts:            queue.Counts{Total: 3, Priority1: 1, Priority2: 2},
	}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	rec := get(t, h, "/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Остатки и статус", "Логи", "2026-01-02"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
}

func TestStatusPage_HaltedBannerShown(t *testing.T) {
	p := &fakeProvider{status: syncengine.Status{Halted: true, HaltReason: "401 Unauthorized"}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	body := get(t, h, "/status").Body.String()
	if !strings.Contains(body, "401 Unauthorized") {
		t.Errorf("halt reason not shown: %s", body)
	}
}

func TestStatusPage_SearchFiltersItemsByBarcode(t *testing.T) {
	p := &fakeProvider{items: []queue.Item{
		{Barcode: "111", Priority: 1},
		{Barcode: "222", Priority: 2},
	}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	body := get(t, h, "/status?q=111").Body.String()
	if !strings.Contains(body, "111") {
		t.Error("expected matching barcode 111 in output")
	}
	if strings.Contains(body, ">222<") {
		t.Error("expected non-matching barcode 222 to be filtered out")
	}
}

func TestStatusPage_ShowsAttentionItemsSeparately(t *testing.T) {
	p := &fakeProvider{items: []queue.Item{
		{Barcode: "999", Attention: true, AttentionReason: "validation error"},
	}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	body := get(t, h, "/status").Body.String()
	if !strings.Contains(body, "validation error") {
		t.Errorf("attention reason not shown: %s", body)
	}
}

func TestSetSyncMode_TogglesAndRedirects(t *testing.T) {
	p := &fakeProvider{}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	rec := postForm(t, h, "/status/mode", url.Values{"mode": {"batch"}})
	if rec.Code != http.StatusSeeOther && rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want a redirect back to /status", rec.Code)
	}
	if len(p.setModeCalls) != 1 || p.setModeCalls[0] != config.SyncModeBatch {
		t.Fatalf("SetSyncMode calls = %+v", p.setModeCalls)
	}
}

func TestSelfCheck_RendersEachResult(t *testing.T) {
	p := &fakeProvider{selfCheck: []syncengine.CheckResult{
		{Name: "content-api", OK: true, Detail: "HTTP 200"},
		{Name: "common-api", OK: false, Detail: "HTTP 401"},
	}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	rec := postForm(t, h, "/status/selfcheck", url.Values{})
	body := rec.Body.String()
	if !strings.Contains(body, "content-api") || !strings.Contains(body, "common-api") {
		t.Errorf("missing check names: %s", body)
	}
	if !strings.Contains(body, "HTTP 401") {
		t.Errorf("missing failing detail: %s", body)
	}
}

func TestLogsPage_ShowsTailOfLogFile(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "wb.log")
	var content strings.Builder
	for i := 0; i < 100; i++ {
		content.WriteString("line-")
		content.WriteString(strings.Repeat("x", 10))
		content.WriteString("\n")
	}
	content.WriteString("UNIQUE_MARKER_LAST_LINE\n")
	os.WriteFile(logPath, []byte(content.String()), 0o644)

	p := &fakeProvider{}
	h := New(p, logPath)

	body := get(t, h, "/logs").Body.String()
	if !strings.Contains(body, "UNIQUE_MARKER_LAST_LINE") {
		t.Errorf("expected the tail of the log file to include the last line: %s", body[:min(200, len(body))])
	}
}

func TestLogsPage_MissingFile_ShowsFriendlyMessage(t *testing.T) {
	p := &fakeProvider{}
	h := New(p, filepath.Join(t.TempDir(), "does-not-exist.log"))

	rec := get(t, h, "/logs")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Логи") {
		t.Error("expected the logs page to render even with no log file yet")
	}
}

func TestRoot_RedirectsToStatus(t *testing.T) {
	p := &fakeProvider{}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))
	rec := get(t, h, "/")
	if rec.Code != http.StatusOK && rec.Code != http.StatusSeeOther && rec.Code != http.StatusFound {
		t.Fatalf("status = %d", rec.Code)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestLiveEndpoint_ReturnsTimingAndPriorityCounts(t *testing.T) {
	next := time.Now().Add(42 * time.Second)
	p := &fakeProvider{status: syncengine.Status{
		SyncInterval: 60 * time.Second,
		NextTickAt:   next,
		Counts:       queue.Counts{Total: 5, Priority1: 3, Priority2: 2, InFlight: 1, Attention: 0},
	}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	rec := get(t, h, "/status/live")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("bad json: %v\n%s", err, rec.Body.String())
	}
	for key, want := range map[string]float64{"priority1": 3, "priority2": 2, "inFlight": 1, "total": 5, "intervalMs": 60000} {
		if got[key] != want {
			t.Errorf("%s = %v, want %v", key, got[key], want)
		}
	}
	for _, key := range []string{"serverNowMs", "nextTickMs", "tickInProgress", "lastTickMs", "paceMs", "cooldownUntilMs"} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing key %q in %s", key, rec.Body.String())
		}
	}
	if int64(got["nextTickMs"].(float64)) != next.UnixMilli() {
		t.Errorf("nextTickMs = %v, want %d", got["nextTickMs"], next.UnixMilli())
	}
}

func TestStatusPage_HasLiveClockAndPriorityChart(t *testing.T) {
	h := New(&fakeProvider{}, filepath.Join(t.TempDir(), "wb.log"))
	body := get(t, h, "/status").Body.String()
	for _, want := range []string{`id="clock"`, `id="countdown"`, `id="chart"`, "/status/live"} {
		if !strings.Contains(body, want) {
			t.Errorf("status page missing %q", want)
		}
	}
}

func TestStatusPage_ShowsWarehouseColumnAndPerWarehouseSummary(t *testing.T) {
	p := &fakeProvider{
		status: syncengine.Status{
			SyncMode: config.SyncModeSingle,
			Warehouses: []syncengine.WarehouseStatus{
				{Name: "Основной", ID: 555, Counts: queue.Counts{Total: 2, Priority2: 2}},
				{Name: "Химки", ID: 666, Counts: queue.Counts{Total: 1, Priority1: 1}},
				{Name: "Дальний", Disabled: true},
			},
		},
		items: []queue.Item{
			{Warehouse: "Основной", Barcode: "111", Desired: 5, Priority: 2},
			{Warehouse: "Химки", Barcode: "111", Desired: 2, Priority: 1},
			{Warehouse: "Химки", Barcode: "999", Attention: true, AttentionReason: "bad"},
		},
	}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))
	body := get(t, h, "/status").Body.String()
	for _, want := range []string{"<th>Склад</th>", "<td>Химки</td>", "<td>Основной</td>", "666", "не найден"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Count(body, "<td>111</td>") != 2 {
		t.Errorf("same barcode on two warehouses must appear twice")
	}
}
