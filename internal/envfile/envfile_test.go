package envfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParse_BasicKeyValue(t *testing.T) {
	m, err := Parse([]byte("WB_TOKEN=abc123\nHTTP_ADDR=:8080\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m["WB_TOKEN"] != "abc123" || m["HTTP_ADDR"] != ":8080" {
		t.Fatalf("got %+v", m)
	}
}

func TestParse_IgnoresCommentsAndBlankLines(t *testing.T) {
	m, err := Parse([]byte("# a comment\n\nWB_TOKEN=abc\n   # indented comment\nFOO=bar\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(m) != 2 {
		t.Fatalf("got %+v, want 2 entries", m)
	}
}

func TestParse_StripsQuotesAndSurroundingWhitespace(t *testing.T) {
	m, err := Parse([]byte(`
WB_TOKEN = "abc 123"
FOO='bar baz'
BARE = plain
`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m["WB_TOKEN"] != "abc 123" {
		t.Errorf("WB_TOKEN = %q", m["WB_TOKEN"])
	}
	if m["FOO"] != "bar baz" {
		t.Errorf("FOO = %q", m["FOO"])
	}
	if m["BARE"] != "plain" {
		t.Errorf("BARE = %q", m["BARE"])
	}
}

func TestParse_AllowsEqualsSignInValue(t *testing.T) {
	m, err := Parse([]byte("JWT=header.payload=.sig==\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m["JWT"] != "header.payload=.sig==" {
		t.Errorf("JWT = %q", m["JWT"])
	}
}

func TestLoad_MissingFile_ReturnsEmptyMapNoError(t *testing.T) {
	m, err := Load(filepath.Join(t.TempDir(), "nope.env"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(m) != 0 {
		t.Fatalf("got %+v, want empty", m)
	}
}

func TestLoad_ReadsRealFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".env")
	os.WriteFile(p, []byte("WB_TOKEN=xyz\n"), 0o644)
	m, err := Load(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m["WB_TOKEN"] != "xyz" {
		t.Fatalf("got %+v", m)
	}
}

func TestLookup_PrefersRealEnvironmentOverFile(t *testing.T) {
	t.Setenv("WBSTOCKS_TEST_VAR", "from-os-env")
	file := map[string]string{"WBSTOCKS_TEST_VAR": "from-dot-env", "ONLY_IN_FILE": "file-value"}

	lookup := Lookup(file)
	v, ok := lookup("WBSTOCKS_TEST_VAR")
	if !ok || v != "from-os-env" {
		t.Errorf("got %q,%v, want the real environment to win", v, ok)
	}
	v, ok = lookup("ONLY_IN_FILE")
	if !ok || v != "file-value" {
		t.Errorf("got %q,%v, want the .env value when nothing else is set", v, ok)
	}
	_, ok = lookup("TOTALLY_UNSET_VAR")
	if ok {
		t.Error("expected ok=false for a variable set nowhere")
	}
}
