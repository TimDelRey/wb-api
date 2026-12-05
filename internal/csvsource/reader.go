// Package csvsource reads the warehouse-exchange stocks.csv file: two
// columns, barcode and remaining quantity, separated by ';'.
package csvsource

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Item is one parsed, valid row: a barcode and the quantity the warehouse
// says is on hand for it.
type Item struct {
	Barcode   string
	Warehouse string // raw warehouse name from the file; "" for the legacy two-column format
	Qty       int64
	Line      int // 1-based line of the first occurrence, for diagnostics
}

// SkippedRow records a line that could not be parsed, so it can be surfaced
// in logs/status instead of silently disappearing.
type SkippedRow struct {
	Line   int
	Raw    string
	Reason string
}

// ReadResult is the outcome of a successful read: zero or more valid items,
// plus any rows that had to be skipped.
type ReadResult struct {
	Items   []Item
	Skipped []SkippedRow
}

// ErrEmptyOrMissing is returned when the file does not exist, is empty, or
// contains no parseable data rows. Per the assignment, this is the trigger
// to zero out every previously known item — handled by the caller, which
// holds the last known-good snapshot; this package only reports the fact.
var ErrEmptyOrMissing = errors.New("csvsource: stocks file is missing or has no data rows")

// Read loads and parses the stocks CSV at path. Two layouts are accepted:
// "barcode;warehouse;quantity" and the legacy "barcode;quantity".
//
// Duplicates of one (warehouse, barcode) are resolved by keeping the smaller quantity (the
// conservative choice: better to under-report stock than oversell).
// Malformed individual rows are skipped and reported rather than failing
// the whole read, since the file is machine-generated and one bad line
// should not zero out the other ~3000 products.
func Read(path string) (ReadResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ReadResult{}, ErrEmptyOrMissing
		}
		return ReadResult{}, fmt.Errorf("csvsource: read %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return ReadResult{}, ErrEmptyOrMissing
	}

	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")

	type key struct{ wh, barcode string }
	byKey := make(map[key]int64)
	lineOf := make(map[key]int)
	order := make([]key, 0, len(lines))
	var skipped []SkippedRow

	for i, line := range lines {
		lineNo := i + 1
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		fields := strings.Split(trimmed, ";")
		if len(fields) < 2 {
			if i == 0 {
				// A genuine single-column header; harmless, just skip it.
				continue
			}
			skipped = append(skipped, SkippedRow{Line: lineNo, Raw: trimmed, Reason: "expected 2 columns separated by ';'"})
			continue
		}

		barcode := strings.TrimSpace(fields[0])
		warehouse := ""
		qtyRaw := strings.TrimSpace(fields[1])
		if len(fields) >= 3 {
			warehouse = strings.TrimSpace(fields[1])
			qtyRaw = strings.TrimSpace(fields[2])
		}

		qty, err := strconv.ParseInt(qtyRaw, 10, 64)
		if err != nil {
			if i == 0 {
				// First line, second column isn't numeric: it's the header
				// ("barcode;quantity"), not a data row.
				continue
			}
			skipped = append(skipped, SkippedRow{Line: lineNo, Raw: trimmed, Reason: "quantity is not an integer"})
			continue
		}
		if qty < 0 {
			skipped = append(skipped, SkippedRow{Line: lineNo, Raw: trimmed, Reason: "negative quantity"})
			continue
		}
		if barcode == "" {
			skipped = append(skipped, SkippedRow{Line: lineNo, Raw: trimmed, Reason: "empty barcode"})
			continue
		}

		k := key{warehouse, barcode}
		if prev, ok := byKey[k]; !ok {
			byKey[k] = qty
			lineOf[k] = lineNo
			order = append(order, k)
		} else if qty < prev {
			byKey[k] = qty
		}
	}

	if len(byKey) == 0 {
		return ReadResult{}, ErrEmptyOrMissing
	}

	items := make([]Item, 0, len(order))
	for _, k := range order {
		items = append(items, Item{Barcode: k.barcode, Warehouse: k.wh, Qty: byKey[k], Line: lineOf[k]})
	}
	return ReadResult{Items: items, Skipped: skipped}, nil
}
