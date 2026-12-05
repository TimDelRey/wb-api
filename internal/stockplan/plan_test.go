package stockplan

import (
	"reflect"
	"testing"
)

type m = map[string]int64

func TestPlan_SubtractsOrdersPerWarehouse(t *testing.T) {
	got := Plan(Input{
		Warehouses: []string{"main", "khim"},
		File:       map[string]m{"main": {"A": 10, "B": 5}, "khim": {"A": 4}},
		Orders:     map[string]m{"main": {"A": 3}, "khim": {"A": 1}},
	})
	want := map[string]m{"main": {"A": 7, "B": 5}, "khim": {"A": 3}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestPlan_NeverNegative(t *testing.T) {
	got := Plan(Input{
		Warehouses: []string{"main"},
		File:       map[string]m{"main": {"A": 2}},
		Orders:     map[string]m{"main": {"A": 9}},
	})
	if got["main"]["A"] != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestPlan_MarkedCappedByCodePoolMinusOrders(t *testing.T) {
	// 3 codes, 1 active order on main -> pool 2; main wants 100-1=99 -> 2, khim gets nothing left.
	got := Plan(Input{
		Warehouses: []string{"main", "khim"},
		File:       map[string]m{"main": {"M": 100}, "khim": {"M": 50}},
		Orders:     map[string]m{"main": {"M": 1}},
		Codes:      m{"M": 3},
		Marked:     map[string]bool{"M": true},
	})
	if got["main"]["M"] != 2 || got["khim"]["M"] != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestPlan_MarkedPoolSharedInWarehouseOrder(t *testing.T) {
	got := Plan(Input{
		Warehouses: []string{"main", "khim"},
		File:       map[string]m{"main": {"M": 1}, "khim": {"M": 50}},
		Codes:      m{"M": 4},
		Marked:     map[string]bool{"M": true},
	})
	if got["main"]["M"] != 1 || got["khim"]["M"] != 3 {
		t.Fatalf("got %v", got)
	}
}

func TestPlan_MarkedWithoutCodesIsZero(t *testing.T) {
	got := Plan(Input{
		Warehouses: []string{"main"},
		File:       map[string]m{"main": {"M": 100}},
		Marked:     map[string]bool{"M": true},
	})
	if got["main"]["M"] != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestPlan_UnmarkedIgnoresCodes(t *testing.T) {
	got := Plan(Input{
		Warehouses: []string{"main"},
		File:       map[string]m{"main": {"A": 7}},
		Codes:      m{"A": 1},
	})
	if got["main"]["A"] != 7 {
		t.Fatalf("got %v", got)
	}
}
