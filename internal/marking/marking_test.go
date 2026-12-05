package marking

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBarcodeFromCode(t *testing.T) {
	cases := map[string]string{
		"010201018143136221rdlvkJfivdZAE93UlbB": "2010181431362",
		"010208651538052121TbAmZD1yw3WUz93GeNa": "2086515380521",
		"01046000000000012155abc":               "4600000000001", // GTIN14 with leading 0 stripped
		"11046000000000012155abc":               "",              // not an AI-01 code
		"0102010":                               "",              // too short
		"":                                      "",
	}
	for code, want := range cases {
		got, ok := BarcodeFromCode(code)
		if (want != "") != ok || got != want {
			t.Errorf("BarcodeFromCode(%q) = %q,%v want %q", code, got, ok, want)
		}
	}
}

func TestLoad_CountsUniqueCodesPerBarcode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "codes.txt")
	data := "010201018143136221rdlvkJfivdZAE93UlbB\r\n" +
		"010201018143136221rdlvkJfivdZAE93UlbB\n" + // duplicate code
		"010201018143136221OTHERserialXXXX93abcd\n" +
		"\n  garbage line  \n" +
		"010208651538052121TbAmZD1yw3WUz93GeNa\n"
	os.WriteFile(p, []byte(data), 0o644)
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got["2010181431362"] != 2 || got["2086515380521"] != 1 || len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}

func TestLoad_MissingFileIsEmptyPool(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "nope.txt"))
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}
