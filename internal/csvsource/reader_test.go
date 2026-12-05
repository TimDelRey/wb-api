package csvsource

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	return p
}

func TestRead_ParsesHeaderAndRows(t *testing.T) {
	p := writeTemp(t, "stocks.csv", "баркод;остаток\n2062371138674;0\n2025810258616;43\n")
	res, err := Read(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("got %d items, want 2: %+v", len(res.Items), res.Items)
	}
	want := map[string]int64{"2062371138674": 0, "2025810258616": 43}
	for _, it := range res.Items {
		if w, ok := want[it.Barcode]; !ok || w != it.Qty {
			t.Errorf("unexpected item %+v", it)
		}
	}
}

func TestRead_DuplicateBarcode_KeepsSmallerQty(t *testing.T) {
	p := writeTemp(t, "stocks.csv", "баркод;остаток\n111;50\n111;7\n111;30\n")
	res, err := Read(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("got %d items, want 1 (deduped)", len(res.Items))
	}
	if res.Items[0].Qty != 7 {
		t.Errorf("Qty = %d, want 7 (the smaller duplicate)", res.Items[0].Qty)
	}
}

func TestRead_MissingFile_ReturnsErrEmptyOrMissing(t *testing.T) {
	_, err := Read(filepath.Join(t.TempDir(), "does-not-exist.csv"))
	if !errors.Is(err, ErrEmptyOrMissing) {
		t.Fatalf("err = %v, want ErrEmptyOrMissing", err)
	}
}

func TestRead_EmptyFile_ReturnsErrEmptyOrMissing(t *testing.T) {
	p := writeTemp(t, "stocks.csv", "")
	_, err := Read(p)
	if !errors.Is(err, ErrEmptyOrMissing) {
		t.Fatalf("err = %v, want ErrEmptyOrMissing", err)
	}
}

func TestRead_HeaderOnly_ReturnsErrEmptyOrMissing(t *testing.T) {
	p := writeTemp(t, "stocks.csv", "баркод;остаток\n")
	_, err := Read(p)
	if !errors.Is(err, ErrEmptyOrMissing) {
		t.Fatalf("err = %v, want ErrEmptyOrMissing", err)
	}
}

func TestRead_NoHeader_StillParsesFirstRowAsData(t *testing.T) {
	// Defensive: if a header is missing (e.g. warehouse software changes),
	// a line whose second column is numeric is data, not a header.
	p := writeTemp(t, "stocks.csv", "222;15\n333;9\n")
	res, err := Read(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("got %d items, want 2", len(res.Items))
	}
}

func TestRead_MalformedRow_IsSkippedNotFatal(t *testing.T) {
	p := writeTemp(t, "stocks.csv", "баркод;остаток\n111;10\nbroken-row\n222;not-a-number\n333;20\n")
	res, err := Read(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("got %d items, want 2 good rows: %+v", len(res.Items), res.Items)
	}
	if len(res.Skipped) != 2 {
		t.Fatalf("got %d skipped, want 2: %+v", len(res.Skipped), res.Skipped)
	}
}

func TestRead_NegativeQty_IsSkipped(t *testing.T) {
	p := writeTemp(t, "stocks.csv", "баркод;остаток\n111;-5\n222;20\n")
	res, err := Read(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Barcode != "222" {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
	if len(res.Skipped) != 1 {
		t.Fatalf("got %d skipped, want 1", len(res.Skipped))
	}
}

func TestRead_TrimsWhitespaceAroundFields(t *testing.T) {
	p := writeTemp(t, "stocks.csv", "баркод;остаток\n 111 ; 10 \n")
	res, err := Read(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Barcode != "111" || res.Items[0].Qty != 10 {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}
