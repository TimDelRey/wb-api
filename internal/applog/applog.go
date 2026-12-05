// Package applog is the detailed request/response log the assignment asks
// for ("подробный лог: каждый запрос и ответ целиком"), plus a couple of
// plain operational lines (tick start/stop, halts). It masks the seller
// token defensively — even though wbclient already masks it before handing
// an Exchange over — and rotates by size so 3000 products a minute doesn't
// grow one file without bound.
package applog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"wbstocks/internal/wbclient"
)

// Config configures a Writer.
type Config struct {
	Path         string
	MaxSizeBytes int64
	Retention    int // how many rotated files (path.1 .. path.N) to keep
	Token        string
}

// Writer appends log lines to Config.Path, rotating by size.
type Writer struct {
	mu        sync.Mutex
	path      string
	maxBytes  int64
	retention int
	token     string
	file      *os.File
	size      int64
}

// New opens (creating if necessary) the log file at cfg.Path, creating its
// parent directory if needed.
func New(cfg Config) (*Writer, error) {
	if cfg.MaxSizeBytes <= 0 {
		cfg.MaxSizeBytes = 50 << 20
	}
	if cfg.Retention <= 0 {
		cfg.Retention = 5
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Path), 0o755); err != nil {
		return nil, fmt.Errorf("applog: create directory: %w", err)
	}
	f, err := os.OpenFile(cfg.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("applog: open %s: %w", cfg.Path, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("applog: stat %s: %w", cfg.Path, err)
	}
	return &Writer{
		path:      cfg.Path,
		maxBytes:  cfg.MaxSizeBytes,
		retention: cfg.Retention,
		token:     cfg.Token,
		file:      f,
		size:      info.Size(),
	}, nil
}

// Close closes the underlying file.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.file.Close()
}

// LogExchange writes one full request/response pair. Implements
// wbclient.Logger.
func (w *Writer) LogExchange(ex wbclient.Exchange) {
	var b strings.Builder
	t := ex.Time
	if t.IsZero() {
		t = time.Now()
	}
	fmt.Fprintf(&b, "=== %s %s %s\n", t.Format(time.RFC3339Nano), ex.Method, ex.URL)
	if ex.RequestHeaders != "" {
		fmt.Fprintf(&b, "--- request headers:\n%s", ex.RequestHeaders)
	}
	fmt.Fprintf(&b, "--- request body:\n%s\n", ex.RequestBody)
	if ex.Err != "" {
		fmt.Fprintf(&b, "--- transport error: %s\n", ex.Err)
	} else {
		fmt.Fprintf(&b, "--- response: %d (%s)\n", ex.StatusCode, ex.Duration)
		if ex.ResponseHeaders != "" {
			fmt.Fprintf(&b, "--- response headers:\n%s", ex.ResponseHeaders)
		}
		fmt.Fprintf(&b, "--- response body:\n%s\n", ex.ResponseBody)
	}
	w.write(w.mask(b.String()))
}

// Infof writes a timestamped informational line.
func (w *Writer) Infof(format string, args ...any) {
	w.writeLevelled("INFO", format, args...)
}

// Errorf writes a timestamped error line.
func (w *Writer) Errorf(format string, args ...any) {
	w.writeLevelled("ERROR", format, args...)
}

func (w *Writer) writeLevelled(level, format string, args ...any) {
	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format(time.RFC3339Nano), level, fmt.Sprintf(format, args...))
	w.write(w.mask(line))
}

func (w *Writer) mask(s string) string {
	if w.token == "" {
		return s
	}
	return strings.ReplaceAll(s, w.token, "***MASKED***")
}

func (w *Writer) write(s string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.size+int64(len(s)) > w.maxBytes && w.size > 0 {
		if err := w.rotateLocked(); err != nil {
			// Best effort: keep logging to the existing file rather than
			// losing the line entirely.
			fmt.Fprintf(os.Stderr, "applog: rotation failed: %v\n", err)
		}
	}
	n, err := w.file.WriteString(s)
	if err != nil {
		fmt.Fprintf(os.Stderr, "applog: write failed: %v\n", err)
		return
	}
	w.size += int64(n)
}

// rotateLocked renames path -> path.1 -> path.2 ... up to retention,
// dropping anything older, then reopens path fresh. Caller must hold w.mu.
func (w *Writer) rotateLocked() error {
	if err := w.file.Close(); err != nil {
		return err
	}

	oldest := fmt.Sprintf("%s.%d", w.path, w.retention)
	os.Remove(oldest) // fine if it doesn't exist
	for i := w.retention - 1; i >= 1; i-- {
		from := fmt.Sprintf("%s.%d", w.path, i)
		to := fmt.Sprintf("%s.%d", w.path, i+1)
		if _, err := os.Stat(from); err == nil {
			os.Rename(from, to)
		}
	}
	if err := os.Rename(w.path, w.path+".1"); err != nil && !os.IsNotExist(err) {
		return err
	}

	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	w.file = f
	w.size = 0
	return nil
}
