package syncengine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"
)

// fakeWB is a small, scriptable stand-in for the three WB API groups used
// in integration-style tests below. It is deliberately simple: a real
// backend's full behaviour is covered at the wbclient layer (httptest
// already proves request/response shapes there); here it only needs to be
// a believable enough peer for the engine's orchestration logic.
type fakeWB struct {
	mu sync.Mutex

	cards      []cardFixture
	warehouses []whFixture

	// actual stock per chrtId, mutated by PUT so GET reflects sent values
	// unless overridden by stubs below.
	actual map[int64]int64

	// putStatus, if set, forces the HTTP status for every PUT regardless
	// of item content (used to simulate 409/429/5xx/4xx scenarios).
	putStatus int
	// putStatusFor forces a status for one specific chrtId (checked before putStatus).
	putStatusFor map[int64]int
	// putRetryAfterSeconds is sent as X-Ratelimit-Retry on throttled PUTs.
	putRetryAfterSeconds int

	putCount    int
	getCount    int
	cardsCalls  int
	pingCalls   map[string]int
	lastPutBody map[string]any

	// getFailFirst makes the first N stock-read POSTs answer 429 (with an
	// X-Ratelimit-Retry of getRetryAfterSeconds).
	getFailFirst         int
	getRetryAfterSeconds int

	// minPutGap, if > 0, makes the server answer 429 to any PUT that
	// arrives sooner than this after the previous accepted PUT — a stand-in
	// for WB's ~1 request/second marketplace limit.
	minPutGap     time.Duration
	lastPutAt     time.Time
	throttledPuts int

	applyPuts bool // if true, a successful PUT updates `actual` (so a later verification read reflects it)
}

type cardFixture struct {
	nmID   int64
	chrtID int64
	skus   []string
}

type whFixture struct {
	id   int64
	name string
}

func newFakeWB() *fakeWB {
	return &fakeWB{
		actual:       map[int64]int64{},
		putStatusFor: map[int64]int{},
		pingCalls:    map[string]int{},
		applyPuts:    true,
	}
}

func (f *fakeWB) server() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.pingCalls[r.Host]++
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/v3/warehouses", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []map[string]any
		for _, wh := range f.warehouses {
			out = append(out, map[string]any{"id": wh.id, "name": wh.name})
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/content/v2/get/cards/list", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.cardsCalls++
		cards := f.cards
		f.mu.Unlock()

		var cardsOut []map[string]any
		for _, c := range cards {
			cardsOut = append(cardsOut, map[string]any{
				"nmID": c.nmID,
				"sizes": []map[string]any{
					{"chrtID": c.chrtID, "skus": c.skus},
				},
			})
		}
		json.NewEncoder(w).Encode(map[string]any{
			"cards":  cardsOut,
			"cursor": map[string]any{"total": len(cards), "updatedAt": "t", "nmID": 0},
		})
	})
	mux.HandleFunc("/api/v3/stocks/", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)

		if r.Method == http.MethodPost {
			f.mu.Lock()
			f.getCount++
			if f.getFailFirst > 0 {
				f.getFailFirst--
				w.Header().Set("X-Ratelimit-Retry", fmt.Sprintf("%d", f.getRetryAfterSeconds))
				f.mu.Unlock()
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			ids, _ := body["chrtIds"].([]any)
			var stocks []map[string]any
			for _, idAny := range ids {
				id := int64(idAny.(float64))
				stocks = append(stocks, map[string]any{"chrtId": id, "amount": f.actual[id]})
			}
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"stocks": stocks})
			return
		}

		// PUT
		f.mu.Lock()
		if f.minPutGap > 0 {
			if time.Since(f.lastPutAt) < f.minPutGap {
				f.throttledPuts++
				w.Header().Set("X-Ratelimit-Retry", "0")
				f.mu.Unlock()
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			f.lastPutAt = time.Now()
		}
		f.putCount++
		f.lastPutBody = body
		stocks, _ := body["stocks"].([]any)
		status := f.putStatus
		if status == 0 {
			status = 200
		}
		// Per-item override wins; if ANY item in the batch has an
		// override, apply the most specific one found.
		for _, s := range stocks {
			m := s.(map[string]any)
			id := int64(m["chrtId"].(float64))
			if st, ok := f.putStatusFor[id]; ok {
				status = st
			}
		}
		if status >= 200 && status < 300 && f.applyPuts {
			for _, s := range stocks {
				m := s.(map[string]any)
				id := int64(m["chrtId"].(float64))
				amt := int64(m["amount"].(float64))
				f.actual[id] = amt
			}
		}
		if status == 409 || status == 429 {
			w.Header().Set("X-Ratelimit-Retry", fmt.Sprintf("%d", f.putRetryAfterSeconds))
		}
		f.mu.Unlock()
		w.WriteHeader(status)
	})
	return httptest.NewServer(mux)
}

func (f *fakeWB) setActual(chrtID, qty int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actual[chrtID] = qty
}

func (f *fakeWB) counts() (puts, gets, cardsCalls int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.putCount, f.getCount, f.cardsCalls
}
