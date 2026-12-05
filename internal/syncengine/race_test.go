package syncengine

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

// TestRace_ConcurrentTicksAndDispatch hammers the engine the way production
// actually runs it: a ticker re-reading the CSV and re-reading actual stock
// concurrently with a pool of workers continuously sending updates — the
// exact combination the assignment asks to be race-free (no race conditions on the
// sync item queue). Run with -race.
func TestRace_ConcurrentTicksAndDispatch(t *testing.T) {
	const nItems = 150
	fw := newFakeWB()
	var csvLines string
	for i := 0; i < nItems; i++ {
		b := fmt.Sprintf("bc%04d", i)
		fw.cards = append(fw.cards, cardFixture{nmID: int64(i), chrtID: int64(1000 + i), skus: []string{b}})
		csvLines += fmt.Sprintf("%s;%d\n", b, i%11)
	}

	e, _ := buildEngine(t, fw, "баркод;остаток\n"+csvLines)
	e.cfg.SyncInterval = 5 * time.Millisecond
	e.cfg.MaxInFlightCeiling = 12
	e.cfg.StartInFlight = 6

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()

	// Concurrently mutate the CSV file underneath the running engine, to
	// make sure a tick reading it overlaps realistically with dispatch.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ctx.Err() == nil; i++ {
			var lines string
			for j := 0; j < nItems; j++ {
				b := fmt.Sprintf("bc%04d", j)
				lines += fmt.Sprintf("%s;%d\n", b, (j+i)%11)
			}
			// Write via a temp file + rename, exactly like state.Save does:
			// os.WriteFile alone truncates-then-writes, so a reader can
			// observe a transiently empty file. A real CSV producer
			// updating the file underneath a running sync should do the
			// same (documented as an operator caveat) — this test models
			// a careful writer rather than papering over a torn read.
			tmp := e.cfg.StocksCSVPath + ".tmp"
			os.WriteFile(tmp, []byte("баркод;остаток\n"+lines), 0o644)
			os.Rename(tmp, e.cfg.StocksCSVPath)
			time.Sleep(5 * time.Millisecond)
		}
	}()

	wg.Wait()
	cancel()
	<-done

	// No crash and no deadlock is the primary assertion (the test
	// finishing at all, under -race, is most of the point); also sanity
	// check the queue is in a coherent state.
	snap := e.q.Snapshot()
	if len(snap) == 0 {
		l := e.logger.(*testLogger)
		l.mu.Lock()
		defer l.mu.Unlock()
		t.Fatalf("expected items to have been tracked; log: %v", l.lines)
	}
	for _, it := range snap {
		if it.InFlight {
			t.Errorf("item %s still marked in-flight after shutdown", it.Barcode)
		}
	}
}
