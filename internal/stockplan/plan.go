// Package stockplan computes the quantity to publish per warehouse and
// barcode: file quantity minus active orders, bounded for marked products by
// the pool of marking codes (an order without a code cannot ship).
package stockplan

// Input is one tick's view of the world. Maps are keyed by warehouse name,
// then barcode.
type Input struct {
	Warehouses []string                    // priority order for sharing the code pool
	File       map[string]map[string]int64 // required quantity from the CSV
	Orders     map[string]map[string]int64 // active orders
	Codes      map[string]int64            // barcode -> available marking codes
	Marked     map[string]bool             // barcodes that need a marking code
}

// Plan returns warehouse -> barcode -> quantity to publish (never negative).
func Plan(in Input) map[string]map[string]int64 {
	out := make(map[string]map[string]int64, len(in.Warehouses))
	pool := map[string]int64{}
	for b := range in.Marked {
		var used int64
		for _, w := range in.Warehouses {
			used += in.Orders[w][b]
		}
		if p := in.Codes[b] - used; p > 0 {
			pool[b] = p
		}
	}
	for _, w := range in.Warehouses {
		res := make(map[string]int64, len(in.File[w]))
		for b, qty := range in.File[w] {
			q := qty - in.Orders[w][b]
			if q < 0 {
				q = 0
			}
			if in.Marked[b] {
				if q > pool[b] {
					q = pool[b]
				}
				pool[b] -= q
			}
			res[b] = q
		}
		out[w] = res
	}
	return out
}
