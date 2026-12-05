package applog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wbstocks/internal/wbclient"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func TestLogExchange_WritesRequestAndResponseInFull(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wb.log")
	w, err := New(Config{Path: path, MaxSizeBytes: 10 << 20, Retention: 3, Token: "sekret"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.LogExchange(wbclient.Exchange{
		Time:         time.Now(),
		Method:       "PUT",
		URL:          "https://marketplace-api.essentq.ru/api/v3/stocks/555",
		RequestBody:  `{"stocks":[{"chrtId":1,"amount":5}]}`,
		StatusCode:   200,
		ResponseBody: `{"result":"ok"}`,
	})

	content := readFile(t, path)
	if !strings.Contains(content, "PUT") || !strings.Contains(content, "/api/v3/stocks/555") {
		t.Errorf("log missing request line: %q", content)
	}
	if !strings.Contains(content, `"chrtId":1`) {
		t.Errorf("log missing full request body: %q", content)
	}
	if !strings.Contains(content, `"result":"ok"`) {
		t.Errorf("log missing full response body: %q", content)
	}
}

func TestLogExchange_MasksTokenEverywhere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wb.log")
	w, err := New(Config{Path: path, MaxSizeBytes: 10 << 20, Retention: 3, Token: "sekret-token-xyz"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.LogExchange(wbclient.Exchange{
		Method:          "GET",
		URL:             "https://common-api.essentq.ru/ping?token=sekret-token-xyz",
		RequestHeaders:  "Authorization: Bearer sekret-token-xyz\n",
		RequestBody:     "irrelevant sekret-token-xyz",
		ResponseBody:    "irrelevant sekret-token-xyz",
		ResponseHeaders: "X-Echo: sekret-token-xyz\n",
	})

	content := readFile(t, path)
	if strings.Contains(content, "sekret-token-xyz") {
		t.Fatalf("log leaked the raw token: %q", content)
	}
}

func TestInfofErrorf_WriteTimestampedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wb.log")
	w, err := New(Config{Path: path, MaxSizeBytes: 10 << 20, Retention: 3})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.Infof("tick started, %d items", 3000)
	w.Errorf("halted: %s", "401 Unauthorized")

	content := readFile(t, path)
	if !strings.Contains(content, "INFO") || !strings.Contains(content, "tick started, 3000 items") {
		t.Errorf("missing info line: %q", content)
	}
	if !strings.Contains(content, "ERROR") || !strings.Contains(content, "401 Unauthorized") {
		t.Errorf("missing error line: %q", content)
	}
}

func TestRotation_RotatesWhenOverSizeAndPrunesRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wb.log")
	// Tiny size cap so a couple of writes force rotation.
	w, err := New(Config{Path: path, MaxSizeBytes: 100, Retention: 2})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	for i := 0; i < 20; i++ {
		w.Infof("line number %d padding-padding-padding-padding", i)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected current log file to exist: %v", err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("expected a rotated file .1 to exist: %v", err)
	}
	if _, err := os.Stat(path + ".3"); err == nil {
		t.Fatalf("retention is 2: a .3 file must not exist")
	}
}

func TestNew_CreatesParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "wb.log")
	w, err := New(Config{Path: path, MaxSizeBytes: 1 << 20, Retention: 1})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected file to exist: %v", err)
	}
}
