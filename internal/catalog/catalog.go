// Package catalog maintains the barcode -> chrtId mapping the sync engine
// needs before it can talk to WB's stock endpoints at all.
//
// WB deprecated the barcode-based "sku" field on the seller-warehouse stock
// endpoints in favour of the numeric "chrtId" (the size id content-api
// assigns when a card is created); the hard cutover already passed (WB
// release notes id=522, 2026-05-20 13:00 MSK — see DECISIONS.md). stocks.csv
// only has barcodes, so this package resolves each one via content-api's
// product card list and keeps that map fresh in the background.
package catalog

import (
	"context"
	"fmt"
	"sync"
	"time"

	"wbstocks/internal/wbclient"
)

// Fetcher is the subset of wbclient.Client this package needs; defined here
// so tests can supply a fake instead of spinning up an HTTP server.
type Fetcher interface {
	GetCardsPage(ctx context.Context, cursor wbclient.Cursor, withPhoto int) (wbclient.CardsPage, wbclient.Response, error)
}

// Catalog holds the current barcode -> chrtId map behind a lock, replaced
// wholesale on each successful Refresh. Reads (Resolve/Snapshot) never
// block on network I/O — they only ever see the last good map.
type Catalog struct {
	mu          sync.RWMutex
	byBarcode   map[string]int64
	vendorCodes map[string]string // barcode -> seller article
	lastRefresh time.Time
	lastErr     error
}

// New returns an empty Catalog. Call Refresh at least once before relying
// on Resolve to return anything.
func New() *Catalog {
	return &Catalog{byBarcode: make(map[string]int64), vendorCodes: make(map[string]string)}
}

// Refresh walks every page of the seller's product cards and replaces the
// map atomically on success. On any error or non-success response, the
// previous map is left untouched — a transient content-api hiccup should
// not make every barcode look "unresolved" and stop the whole sync.
func (c *Catalog) Refresh(ctx context.Context, fetcher Fetcher, pageSize int) (wbclient.Response, error) {
	next := make(map[string]int64)
	nextVendor := make(map[string]string)
	cursor := wbclient.Cursor{Limit: pageSize}

	const maxPages = 1000 // safety valve against a pagination bug looping forever
	for page := 0; page < maxPages; page++ {
		result, res, err := fetcher.GetCardsPage(ctx, cursor, -1)
		if err != nil {
			c.recordErr(err)
			return res, fmt.Errorf("catalog: fetch cards page: %w", err)
		}
		if res.Class != wbclient.ClassSuccess {
			err := fmt.Errorf("catalog: content-api returned %s (HTTP %d): %s", res.Class, res.HTTPStatus, res.Message)
			c.recordErr(err)
			return res, err
		}

		for _, card := range result.Cards {
			for _, size := range card.Sizes {
				for _, sku := range size.Skus {
					next[sku] = size.ChrtID
					nextVendor[sku] = card.VendorCode
				}
			}
		}

		if len(result.Cards) < cursor.Limit {
			break // last page
		}
		cursor = wbclient.Cursor{
			Limit:     pageSize,
			UpdatedAt: result.Cursor.UpdatedAt,
			NmID:      result.Cursor.NmID,
		}
	}

	c.mu.Lock()
	c.byBarcode = next
	c.vendorCodes = nextVendor
	c.lastRefresh = time.Now()
	c.lastErr = nil
	c.mu.Unlock()
	return wbclient.Response{Class: wbclient.ClassSuccess}, nil
}

func (c *Catalog) recordErr(err error) {
	c.mu.Lock()
	c.lastErr = err
	c.mu.Unlock()
}

// Resolve looks up the chrtId for a barcode, if the catalog has ever seen
// it.
func (c *Catalog) Resolve(barcode string) (int64, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	id, ok := c.byBarcode[barcode]
	return id, ok
}

// Snapshot returns a copy of the whole barcode -> chrtId map, e.g. to feed
// queue.Reconcile in one call instead of resolving one barcode at a time.
func (c *Catalog) Snapshot() map[string]int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]int64, len(c.byBarcode))
	for k, v := range c.byBarcode {
		out[k] = v
	}
	return out
}

// LastRefresh reports when the map was last successfully replaced (zero
// value if never).
func (c *Catalog) LastRefresh() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastRefresh
}

// LastError reports the error from the most recent failed refresh attempt,
// if the most recent attempt failed (nil otherwise, including if a later
// successful refresh happened after a failure).
func (c *Catalog) LastError() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastErr
}

// VendorCodes returns a copy of the barcode -> seller article (vendorCode) map.
func (c *Catalog) VendorCodes() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]string, len(c.vendorCodes))
	for k, v := range c.vendorCodes {
		out[k] = v
	}
	return out
}
