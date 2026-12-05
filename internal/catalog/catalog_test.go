package catalog

import (
	"context"
	"errors"
	"testing"
	"time"

	"wbstocks/internal/wbclient"
)

type fakePage struct {
	cards      []wbclient.Card
	nextCursor wbclient.Cursor
	class      wbclient.Classification
	status     int
}

type fakeFetcher struct {
	pages []fakePage
	calls []wbclient.Cursor
	err   error
}

func (f *fakeFetcher) GetCardsPage(ctx context.Context, cursor wbclient.Cursor, withPhoto int) (wbclient.CardsPage, wbclient.Response, error) {
	f.calls = append(f.calls, cursor)
	if f.err != nil {
		return wbclient.CardsPage{}, wbclient.Response{}, f.err
	}
	idx := len(f.calls) - 1
	if idx >= len(f.pages) {
		return wbclient.CardsPage{}, wbclient.Response{Class: wbclient.ClassSuccess, HTTPStatus: 200}, nil
	}
	p := f.pages[idx]
	page := wbclient.CardsPage{Cards: p.cards}
	page.Cursor.Total = p.nextCursor.Limit // unused by catalog, fine
	page.Cursor.UpdatedAt = p.nextCursor.UpdatedAt
	page.Cursor.NmID = p.nextCursor.NmID
	status := p.status
	if status == 0 {
		status = 200
	}
	return page, wbclient.Response{Class: p.class, HTTPStatus: status}, nil
}

func TestRefresh_SinglePage_BuildsBarcodeToChrtIDMap(t *testing.T) {
	f := &fakeFetcher{pages: []fakePage{
		{
			cards: []wbclient.Card{
				{NmID: 1, Sizes: []wbclient.CardSize{{ChrtID: 100, Skus: []string{"aaa", "bbb"}}}},
			},
			class: wbclient.ClassSuccess,
		},
	}}
	c := New()
	res, err := c.Refresh(context.Background(), f, 100)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != wbclient.ClassSuccess {
		t.Fatalf("got %+v", res)
	}

	if id, ok := c.Resolve("aaa"); !ok || id != 100 {
		t.Errorf("Resolve(aaa) = %d,%v, want 100,true", id, ok)
	}
	if id, ok := c.Resolve("bbb"); !ok || id != 100 {
		t.Errorf("Resolve(bbb) = %d,%v, want 100,true", id, ok)
	}
	if _, ok := c.Resolve("unknown"); ok {
		t.Error("Resolve(unknown) should be false")
	}
}

func TestRefresh_MultiplePages_FollowsCursorUntilShortPage(t *testing.T) {
	full := make([]wbclient.Card, 100)
	for i := range full {
		full[i] = wbclient.Card{NmID: int64(i), Sizes: []wbclient.CardSize{{ChrtID: int64(i), Skus: []string{barcodeFor(i)}}}}
	}
	last := wbclient.Card{NmID: 999, Sizes: []wbclient.CardSize{{ChrtID: 999, Skus: []string{"final"}}}}

	f := &fakeFetcher{pages: []fakePage{
		{cards: full, nextCursor: wbclient.Cursor{UpdatedAt: "t1", NmID: 50}, class: wbclient.ClassSuccess},
		{cards: []wbclient.Card{last}, class: wbclient.ClassSuccess},
	}}
	c := New()
	_, err := c.Refresh(context.Background(), f, 100)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(f.calls) != 2 {
		t.Fatalf("expected 2 page requests, got %d: %+v", len(f.calls), f.calls)
	}
	if f.calls[1].UpdatedAt != "t1" || f.calls[1].NmID != 50 {
		t.Fatalf("second request did not use returned cursor: %+v", f.calls[1])
	}
	if id, ok := c.Resolve("final"); !ok || id != 999 {
		t.Errorf("Resolve(final) = %d,%v", id, ok)
	}
	if id, ok := c.Resolve(barcodeFor(42)); !ok || id != 42 {
		t.Errorf("Resolve(%s) = %d,%v", barcodeFor(42), id, ok)
	}
}

func TestRefresh_FetchError_LeavesPreviousMapUntouched(t *testing.T) {
	f1 := &fakeFetcher{pages: []fakePage{
		{cards: []wbclient.Card{{NmID: 1, Sizes: []wbclient.CardSize{{ChrtID: 1, Skus: []string{"known"}}}}}, class: wbclient.ClassSuccess},
	}}
	c := New()
	if _, err := c.Refresh(context.Background(), f1, 100); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	f2 := &fakeFetcher{err: errors.New("network down")}
	_, err := c.Refresh(context.Background(), f2, 100)
	if err == nil {
		t.Fatal("expected an error from the failing refresh")
	}

	// Stale-but-present data is better than wiping the map on a transient
	// content-api hiccup.
	if id, ok := c.Resolve("known"); !ok || id != 1 {
		t.Errorf("Resolve(known) = %d,%v, want the map to survive a failed refresh", id, ok)
	}
}

func TestRefresh_NonSuccessResponse_ReturnsErrorAndKeepsOldMap(t *testing.T) {
	f1 := &fakeFetcher{pages: []fakePage{
		{cards: []wbclient.Card{{NmID: 1, Sizes: []wbclient.CardSize{{ChrtID: 1, Skus: []string{"known"}}}}}, class: wbclient.ClassSuccess},
	}}
	c := New()
	if _, err := c.Refresh(context.Background(), f1, 100); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	f2 := &fakeFetcher{pages: []fakePage{{class: wbclient.ClassFatal, status: 401}}}
	res, err := c.Refresh(context.Background(), f2, 100)
	if err == nil {
		t.Fatal("expected an error when content-api responds 401")
	}
	if res.Class != wbclient.ClassFatal {
		t.Fatalf("got %+v, want fatal classification surfaced to the caller", res)
	}
	if id, ok := c.Resolve("known"); !ok || id != 1 {
		t.Error("old map should survive a failed refresh")
	}
}

func TestLastRefresh_UpdatesOnSuccessOnly(t *testing.T) {
	c := New()
	if !c.LastRefresh().IsZero() {
		t.Fatal("LastRefresh should start zero")
	}
	f := &fakeFetcher{pages: []fakePage{{class: wbclient.ClassSuccess}}}
	before := time.Now()
	if _, err := c.Refresh(context.Background(), f, 100); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c.LastRefresh().Before(before) {
		t.Fatal("LastRefresh should be set to roughly now after a successful refresh")
	}
}

func barcodeFor(i int) string {
	digits := "0123456789"
	if i == 0 {
		return "bc-0"
	}
	s := ""
	n := i
	for n > 0 {
		s = string(digits[n%10]) + s
		n /= 10
	}
	return "bc-" + s
}

func TestRefresh_StoresVendorCodePerBarcode(t *testing.T) {
	f := &fakeFetcher{pages: []fakePage{{
		cards: []wbclient.Card{{NmID: 1, VendorCode: "TS-0320", Sizes: []wbclient.CardSize{{ChrtID: 100, Skus: []string{"aaa", "bbb"}}}}},
		class: wbclient.ClassSuccess,
	}}}
	c := New()
	if _, err := c.Refresh(context.Background(), f, 100); err != nil {
		t.Fatal(err)
	}
	vc := c.VendorCodes()
	if vc["aaa"] != "TS-0320" || vc["bbb"] != "TS-0320" || len(vc) != 2 {
		t.Fatalf("vendor codes = %v", vc)
	}
}
