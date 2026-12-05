// Package orders tracks FBS assignments (orders) so the stock published to
// WB can exclude goods already promised to buyers. It reads in batches:
// all new orders in one request, the full recent list in 1000-order pages,
// and statuses 1000 ids per request; finished orders are cached and never
// asked about again.
package orders

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"wbstocks/internal/wbclient"
)

const (
	pageSize    = 1000
	statusBatch = 1000
)

// API is what the tracker needs from WB (the engine supplies a rate-gated
// implementation that turns non-success responses into errors).
type API interface {
	GetNewOrders(ctx context.Context) ([]wbclient.Order, error)
	GetOrders(ctx context.Context, next int64, from, to time.Time, limit int) (wbclient.OrdersPage, error)
	GetOrderStatuses(ctx context.Context, ids []int64) ([]wbclient.OrderStatus, error)
}

// Key identifies a stock line on WB: warehouse and size (chrtId).
type Key struct {
	WarehouseID int64
	ChrtID      int64
}

type rec struct {
	key      Key
	status   string // supplierStatus; "" = unknown yet
	terminal bool
}

// Tracker holds every order seen recently. Safe for concurrent use.
type Tracker struct {
	mu       sync.Mutex
	orders   map[int64]*rec
	lastFull time.Time
}

// New returns an empty Tracker.
func New() *Tracker { return &Tracker{orders: map[int64]*rec{}} }

// Ready reports whether a full pass has succeeded at least once, i.e. the
// active-order picture is complete enough to compute stock from.
func (t *Tracker) Ready() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.lastFull.IsZero()
}

// NeedsFull reports whether the full list/status pass is due.
func (t *Tracker) NeedsFull(now time.Time, every time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastFull.IsZero() || now.Sub(t.lastFull) >= every
}

func isActive(s wbclient.OrderStatus) bool {
	if s.SupplierStatus != "new" && s.SupplierStatus != "confirm" {
		return false
	}
	w := strings.ToLower(s.WBStatus)
	return !(strings.HasPrefix(w, "cancel") || strings.HasPrefix(w, "declined") || w == "defect" || w == "sold")
}

// Refresh updates the tracker. Every call reads the new orders; full adds the
// recent order list and re-checks the statuses of all unfinished orders. On
// error the previously known orders are kept.
func (t *Tracker) Refresh(ctx context.Context, api API, now time.Time, full bool, lookbackDays int) error {
	fresh, err := api.GetNewOrders(ctx)
	if err != nil {
		return err
	}

	t.mu.Lock()
	inNew := make(map[int64]struct{}, len(fresh))
	for _, o := range fresh {
		inNew[o.ID] = struct{}{}
		t.orders[o.ID] = &rec{key: Key{o.WarehouseID, o.ChrtID}, status: "new"}
	}
	var recheck []int64
	for id, r := range t.orders {
		if _, ok := inNew[id]; !ok && r.status == "new" && !r.terminal {
			recheck = append(recheck, id) // left the "new" list: confirmed or cancelled
		}
	}
	t.mu.Unlock()

	if full {
		to := now
		from := now.Add(-time.Duration(lookbackDays) * 24 * time.Hour)
		var next int64
		for {
			page, err := api.GetOrders(ctx, next, from, to, pageSize)
			if err != nil {
				return err
			}
			t.mu.Lock()
			for _, o := range page.Orders {
				if _, ok := t.orders[o.ID]; !ok {
					t.orders[o.ID] = &rec{key: Key{o.WarehouseID, o.ChrtID}}
				}
			}
			t.mu.Unlock()
			// Stop on an empty page or a cursor that does not advance; the one
			// extra empty request per full pass is cheap.
			if len(page.Orders) == 0 || page.Next == next {
				break
			}
			next = page.Next
		}
		t.mu.Lock()
		recheck = recheck[:0]
		for id, r := range t.orders {
			if !r.terminal {
				if _, isNew := inNew[id]; !isNew {
					recheck = append(recheck, id)
				}
			}
		}
		t.mu.Unlock()
	}

	sort.Slice(recheck, func(i, j int) bool { return recheck[i] < recheck[j] })
	for i := 0; i < len(recheck); i += statusBatch {
		end := i + statusBatch
		if end > len(recheck) {
			end = len(recheck)
		}
		sts, err := api.GetOrderStatuses(ctx, recheck[i:end])
		if err != nil {
			return err
		}
		t.mu.Lock()
		for _, s := range sts {
			if r, ok := t.orders[s.ID]; ok {
				r.status = s.SupplierStatus
				r.terminal = !isActive(s)
			}
		}
		t.mu.Unlock()
	}

	if full {
		t.mu.Lock()
		t.lastFull = now
		t.mu.Unlock()
	}
	return nil
}

// Active returns the number of active (new or confirmed, not cancelled)
// orders per warehouse and size.
func (t *Tracker) Active() map[Key]int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[Key]int64{}
	for _, r := range t.orders {
		if !r.terminal && (r.status == "new" || r.status == "confirm") {
			out[r.key]++
		}
	}
	return out
}
