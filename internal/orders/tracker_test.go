package orders

import (
	"context"
	"testing"
	"time"

	"wbstocks/internal/wbclient"
)

type fakeAPI struct {
	newOrders  []wbclient.Order
	listed     []wbclient.Order
	statuses   map[int64]wbclient.OrderStatus
	newCalls   int
	listCalls  int
	statusReqs [][]int64
	pageSize   int
	failNew    bool
}

func (f *fakeAPI) GetNewOrders(ctx context.Context) ([]wbclient.Order, error) {
	f.newCalls++
	if f.failNew {
		return nil, errBoom
	}
	return f.newOrders, nil
}

func (f *fakeAPI) GetOrders(ctx context.Context, next int64, from, to time.Time, limit int) (wbclient.OrdersPage, error) {
	f.listCalls++
	size := f.pageSize
	if size == 0 {
		size = limit
	}
	start := int(next)
	end := start + size
	if end > len(f.listed) {
		end = len(f.listed)
	}
	return wbclient.OrdersPage{Orders: f.listed[start:end], Next: int64(end)}, nil
}

func (f *fakeAPI) GetOrderStatuses(ctx context.Context, ids []int64) ([]wbclient.OrderStatus, error) {
	f.statusReqs = append(f.statusReqs, append([]int64(nil), ids...))
	var out []wbclient.OrderStatus
	for _, id := range ids {
		if s, ok := f.statuses[id]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

type boom struct{}

func (boom) Error() string { return "boom" }

var errBoom = boom{}

func st(id int64, s string) wbclient.OrderStatus {
	return wbclient.OrderStatus{ID: id, SupplierStatus: s, WBStatus: "waiting"}
}

func TestRefresh_NewOrdersCountAsActive(t *testing.T) {
	api := &fakeAPI{newOrders: []wbclient.Order{{ID: 1, WarehouseID: 10, ChrtID: 100}, {ID: 2, WarehouseID: 10, ChrtID: 100}, {ID: 3, WarehouseID: 20, ChrtID: 100}}}
	tr := New()
	if err := tr.Refresh(context.Background(), api, time.Now(), false, 14); err != nil {
		t.Fatal(err)
	}
	a := tr.Active()
	if a[Key{10, 100}] != 2 || a[Key{20, 100}] != 1 {
		t.Fatalf("active = %v", a)
	}
}

func TestRefresh_Full_ListsPagesAndBatchesStatuses_OnlyNewAndConfirmActive(t *testing.T) {
	api := &fakeAPI{
		listed: []wbclient.Order{
			{ID: 1, WarehouseID: 10, ChrtID: 100}, {ID: 2, WarehouseID: 10, ChrtID: 100},
			{ID: 3, WarehouseID: 10, ChrtID: 100}, {ID: 4, WarehouseID: 10, ChrtID: 100},
		},
		pageSize: 2,
		statuses: map[int64]wbclient.OrderStatus{1: st(1, "confirm"), 2: st(2, "cancel"), 3: st(3, "complete"), 4: st(4, "new")},
	}
	tr := New()
	if err := tr.Refresh(context.Background(), api, time.Now(), true, 14); err != nil {
		t.Fatal(err)
	}
	if got := tr.Active()[Key{10, 100}]; got != 2 {
		t.Fatalf("active = %d, want 2 (confirm+new)", got)
	}
	if api.listCalls < 2 {
		t.Errorf("listCalls = %d, want paging", api.listCalls)
	}
	if len(api.statusReqs) != 1 || len(api.statusReqs[0]) != 4 {
		t.Errorf("status requests = %v, want one batch of 4", api.statusReqs)
	}
}

func TestRefresh_CancelledByWBStatusIsNotActive(t *testing.T) {
	api := &fakeAPI{
		listed:   []wbclient.Order{{ID: 1, WarehouseID: 10, ChrtID: 100}},
		statuses: map[int64]wbclient.OrderStatus{1: {ID: 1, SupplierStatus: "confirm", WBStatus: "canceled_by_client"}},
	}
	tr := New()
	tr.Refresh(context.Background(), api, time.Now(), true, 14)
	if got := tr.Active()[Key{10, 100}]; got != 0 {
		t.Fatalf("active = %d", got)
	}
}

func TestRefresh_TerminalStatusesAreCachedNotRequestedAgain(t *testing.T) {
	api := &fakeAPI{
		listed:   []wbclient.Order{{ID: 1, WarehouseID: 10, ChrtID: 100}, {ID: 2, WarehouseID: 10, ChrtID: 100}},
		statuses: map[int64]wbclient.OrderStatus{1: st(1, "complete"), 2: st(2, "confirm")},
	}
	tr := New()
	tr.Refresh(context.Background(), api, time.Now(), true, 14)
	tr.Refresh(context.Background(), api, time.Now(), true, 14)
	if len(api.statusReqs) != 2 || len(api.statusReqs[1]) != 1 || api.statusReqs[1][0] != 2 {
		t.Fatalf("status requests = %v", api.statusReqs)
	}
}

func TestRefresh_OrderVanishedFromNew_IsRecheckedImmediately(t *testing.T) {
	api := &fakeAPI{
		newOrders: []wbclient.Order{{ID: 1, WarehouseID: 10, ChrtID: 100}},
		statuses:  map[int64]wbclient.OrderStatus{1: st(1, "cancel")},
	}
	tr := New()
	tr.Refresh(context.Background(), api, time.Now(), false, 14)
	if tr.Active()[Key{10, 100}] != 1 {
		t.Fatal("expected active after first refresh")
	}
	api.newOrders = nil
	tr.Refresh(context.Background(), api, time.Now(), false, 14)
	if got := tr.Active()[Key{10, 100}]; got != 0 {
		t.Fatalf("active = %d, want 0 after cancel", got)
	}
}

func TestRefresh_StatusesAreBatchedBy1000(t *testing.T) {
	api := &fakeAPI{statuses: map[int64]wbclient.OrderStatus{}}
	for i := int64(1); i <= 2500; i++ {
		api.listed = append(api.listed, wbclient.Order{ID: i, WarehouseID: 1, ChrtID: 1})
		api.statuses[i] = st(i, "confirm")
	}
	tr := New()
	if err := tr.Refresh(context.Background(), api, time.Now(), true, 14); err != nil {
		t.Fatal(err)
	}
	if len(api.statusReqs) != 3 || len(api.statusReqs[0]) != 1000 || len(api.statusReqs[2]) != 500 {
		t.Fatalf("batches = %d", len(api.statusReqs))
	}
	if tr.Active()[Key{1, 1}] != 2500 {
		t.Fatal("active mismatch")
	}
}

func TestRefresh_FailureKeepsLastKnownOrders(t *testing.T) {
	api := &fakeAPI{newOrders: []wbclient.Order{{ID: 1, WarehouseID: 10, ChrtID: 100}}}
	tr := New()
	tr.Refresh(context.Background(), api, time.Now(), false, 14)
	api.failNew = true
	if err := tr.Refresh(context.Background(), api, time.Now(), false, 14); err == nil {
		t.Fatal("expected error")
	}
	if tr.Active()[Key{10, 100}] != 1 {
		t.Fatal("last known orders must survive a failed refresh")
	}
}

func TestNeedsFull(t *testing.T) {
	tr := New()
	now := time.Now()
	if !tr.NeedsFull(now, time.Minute) {
		t.Fatal("never refreshed -> needs full")
	}
	api := &fakeAPI{}
	tr.Refresh(context.Background(), api, now, true, 14)
	if tr.NeedsFull(now.Add(30*time.Second), time.Minute) || !tr.NeedsFull(now.Add(2*time.Minute), time.Minute) {
		t.Fatal("NeedsFull interval logic wrong")
	}
}
