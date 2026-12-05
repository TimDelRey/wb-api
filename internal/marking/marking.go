// Package marking reads the pool of Chestny Znak marking codes and maps
// each code to the product barcode it belongs to. A marked product's order
// cannot ship without a code, so the pool bounds what may be offered for sale.
package marking

import (
	"os"
	"strings"
)

// BarcodeFromCode extracts the product barcode from a GS1 code of the form
// 01<GTIN14>21<serial>...: the barcode is the GTIN-14 without its leading
// zero (EAN-13 padded to 14 digits).
func BarcodeFromCode(code string) (string, bool) {
	code = strings.TrimSpace(code)
	if len(code) < 16 || !strings.HasPrefix(code, "01") {
		return "", false
	}
	gtin := code[2:16]
	for _, r := range gtin {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	if gtin[0] == '0' {
		gtin = gtin[1:]
	}
	return gtin, true
}

// Load reads the codes file and returns barcode -> number of distinct codes.
// A missing file is an empty pool, not an error. Unparseable lines are ignored.
func Load(path string) (map[string]int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]int64{}, nil
		}
		return nil, err
	}
	seen := map[string]struct{}{}
	out := map[string]int64{}
	for _, line := range strings.Split(string(data), "\n") {
		code := strings.TrimSpace(line)
		b, ok := BarcodeFromCode(code)
		if !ok {
			continue
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		out[b]++
	}
	return out, nil
}
