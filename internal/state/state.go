// Package state persists a snapshot of the sync engine's status to a local
// JSON file, so the status page ("когда был последний проход, сколько
// товаров обновлено и что не прошло") survives a service restart. No
// database is used, per the project's own constraint — just one file,
// written atomically.
package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"wbstocks/internal/csvsource"
	"wbstocks/internal/queue"
)

// Snapshot is everything the status page needs that would otherwise be
// lost on restart.
type Snapshot struct {
	SavedAt           time.Time
	LastTickAt        time.Time
	LastTickDuration  time.Duration
	Counts            queue.Counts
	AchievedPerMinute float64
	ConcurrencyLimit  int
	SyncMode          string
	Halted            bool
	HaltReason        string
	SkippedCSVRows    []csvsource.SkippedRow
	Items             []queue.Item
}

// Load reads the snapshot at path. A missing file is not an error — it
// just means the service has never completed a tick yet — and returns a
// zero-value Snapshot. Any other read or decode failure is returned.
func Load(path string) (Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Snapshot{}, nil
		}
		return Snapshot{}, fmt.Errorf("state: read %s: %w", path, err)
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return Snapshot{}, fmt.Errorf("state: decode %s: %w", path, err)
	}
	return snap, nil
}

// Save writes snap to path, replacing whatever was there. It writes to a
// temporary file in the same directory and renames it into place, so a
// crash mid-write can never leave a half-written, unparseable state file
// behind — Load will always see either the old or the new snapshot.
func Save(path string, snap Snapshot) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("state: create directory %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("state: encode: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("state: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no-op once the rename below succeeds

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("state: write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("state: close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("state: rename into place: %w", err)
	}
	return nil
}
