package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"wbstocks/internal/csvsource"
	"wbstocks/internal/queue"
)

func TestLoad_MissingFile_ReturnsZeroValueNoError(t *testing.T) {
	snap, err := Load(filepath.Join(t.TempDir(), "nested", "state.json"))
	if err != nil {
		t.Fatalf("unexpected error on first run: %v", err)
	}
	if !snap.SavedAt.IsZero() {
		t.Fatalf("expected zero-value snapshot, got %+v", snap)
	}
}

func TestSaveThenLoad_RoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "state.json")
	now := time.Now().Truncate(time.Millisecond)

	snap := Snapshot{
		SavedAt:           now,
		LastTickAt:        now.Add(-time.Minute),
		LastTickDuration:  2500 * time.Millisecond,
		Counts:            queue.Counts{Total: 10, Priority1: 3, Priority2: 6, Attention: 1, InFlight: 0, Unresolved: 1},
		AchievedPerMinute: 42.5,
		ConcurrencyLimit:  7,
		SyncMode:          "single",
		Halted:            true,
		HaltReason:        "401 Unauthorized",
		SkippedCSVRows: []csvsource.SkippedRow{
			{Line: 5, Raw: "broken", Reason: "expected 2 columns separated by ';'"},
		},
		Items: []queue.Item{
			{Barcode: "111", ChrtID: 555, Desired: 10, Actual: 3, HasActual: true, Priority: 1, DirtySince: now.Add(-time.Hour)},
		},
	}

	if err := Save(path, snap); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !got.SavedAt.Equal(snap.SavedAt) {
		t.Errorf("SavedAt = %v, want %v", got.SavedAt, snap.SavedAt)
	}
	if !got.LastTickAt.Equal(snap.LastTickAt) {
		t.Errorf("LastTickAt = %v, want %v", got.LastTickAt, snap.LastTickAt)
	}
	if got.LastTickDuration != snap.LastTickDuration {
		t.Errorf("LastTickDuration = %v, want %v", got.LastTickDuration, snap.LastTickDuration)
	}
	if got.Counts != snap.Counts {
		t.Errorf("Counts = %+v, want %+v", got.Counts, snap.Counts)
	}
	if got.AchievedPerMinute != snap.AchievedPerMinute {
		t.Errorf("AchievedPerMinute = %v, want %v", got.AchievedPerMinute, snap.AchievedPerMinute)
	}
	if got.ConcurrencyLimit != snap.ConcurrencyLimit {
		t.Errorf("ConcurrencyLimit = %v, want %v", got.ConcurrencyLimit, snap.ConcurrencyLimit)
	}
	if got.SyncMode != snap.SyncMode {
		t.Errorf("SyncMode = %v, want %v", got.SyncMode, snap.SyncMode)
	}
	if got.Halted != snap.Halted || got.HaltReason != snap.HaltReason {
		t.Errorf("Halted/HaltReason = %v/%v, want %v/%v", got.Halted, got.HaltReason, snap.Halted, snap.HaltReason)
	}
	if len(got.SkippedCSVRows) != 1 || got.SkippedCSVRows[0].Reason != snap.SkippedCSVRows[0].Reason {
		t.Errorf("SkippedCSVRows = %+v", got.SkippedCSVRows)
	}
	if len(got.Items) != 1 || got.Items[0].Barcode != "111" || got.Items[0].ChrtID != 555 {
		t.Errorf("Items = %+v", got.Items)
	}
	if !got.Items[0].DirtySince.Equal(snap.Items[0].DirtySince) {
		t.Errorf("Items[0].DirtySince = %v, want %v", got.Items[0].DirtySince, snap.Items[0].DirtySince)
	}
}

func TestSave_CreatesParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "c", "state.json")
	if err := Save(path, Snapshot{SavedAt: time.Now()}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected file to exist: %v", err)
	}
}

func TestSave_OverwritesCompletely_NoStaleMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := Save(path, Snapshot{SavedAt: time.Now(), ConcurrencyLimit: 1, Items: []queue.Item{{Barcode: "a"}, {Barcode: "b"}}}); err != nil {
		t.Fatalf("Save 1: %v", err)
	}
	if err := Save(path, Snapshot{SavedAt: time.Now(), ConcurrencyLimit: 9, Items: []queue.Item{{Barcode: "c"}}}); err != nil {
		t.Fatalf("Save 2: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.ConcurrencyLimit != 9 || len(got.Items) != 1 || got.Items[0].Barcode != "c" {
		t.Fatalf("got %+v, want a clean overwrite", got)
	}
}

func TestLoad_CorruptFile_ReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected an error for corrupt JSON")
	}
}
