// Command wbstocks is the FBS stock-sync service: reads stocks.csv once a
// minute, keeps Wildberries' seller-warehouse stock in sync with it through
// a rate-adaptive priority queue, and serves a small status/log UI.
//
// Usage:
//
//	wbstocks                 run the continuous service (HTTP UI on $HTTP_ADDR)
//	wbstocks -once            do one full pass (CSV -> WB) and exit
//	wbstocks -selfcheck       check connectivity to all three API addresses and exit
//
// Configuration is read from environment variables, optionally supplemented
// by a .env file (see .env.example) in the current directory or at -env.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"wbstocks/internal/applog"
	"wbstocks/internal/catalog"
	"wbstocks/internal/config"
	"wbstocks/internal/envfile"
	"wbstocks/internal/queue"
	"wbstocks/internal/ratecontrol"
	"wbstocks/internal/syncengine"
	"wbstocks/internal/wbclient"
	"wbstocks/internal/webui"
)

func main() {
	once := flag.Bool("once", false, "do one full sync pass and exit, instead of running continuously")
	selfCheck := flag.Bool("selfcheck", false, "check connectivity to content/marketplace/common API addresses and exit")
	envPath := flag.String("env", ".env", "path to a .env file (optional; real environment variables always take precedence)")
	flag.Parse()

	if err := run(*once, *selfCheck, *envPath); err != nil {
		fmt.Fprintln(os.Stderr, "wbstocks:", err)
		os.Exit(1)
	}
}

func run(once, selfCheck bool, envPath string) error {
	fileEnv, err := envfile.Load(envPath)
	if err != nil {
		return fmt.Errorf("load %s: %w", envPath, err)
	}
	cfg, err := config.Load(envfile.Lookup(fileEnv))
	if err != nil {
		return err
	}

	logWriter, err := applog.New(applog.Config{
		Path:         cfg.LogFilePath,
		MaxSizeBytes: int64(cfg.LogMaxSizeMB) << 20,
		Retention:    cfg.LogRetentionFiles,
		Token:        cfg.WBToken,
	})
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer logWriter.Close()

	client := wbclient.New(wbclient.Config{
		Token:              cfg.WBToken,
		ContentAPIBase:     cfg.ContentAPIBase,
		MarketplaceAPIBase: cfg.MarketplaceAPIBase,
		CommonAPIBase:      cfg.CommonAPIBase,
		HTTPClient:         &http.Client{Timeout: cfg.HTTPRequestTimeout},
		RequestTimeout:     cfg.HTTPRequestTimeout,
		Logger:             logWriter,
	})

	q := queue.New()
	cat := catalog.New()
	rate := ratecontrol.New(ratecontrol.Config{
		Start: cfg.StartInFlight,
		Min:   cfg.MinInFlight,
		Max:   cfg.MaxInFlightCeiling,

		StartInterval: cfg.RateStartInterval,
		MinInterval:   cfg.RateMinInterval,
		MaxInterval:   cfg.RateMaxInterval,
	})
	engine := syncengine.New(cfg, q, cat, client, rate, logWriter, cfg.StateFilePath)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if selfCheck {
		results := engine.SelfCheck(ctx)
		ok := true
		for _, r := range results {
			status := "OK"
			if !r.OK {
				status = "FAIL"
				ok = false
			}
			fmt.Printf("%-18s %-4s %s\n", r.Name, status, r.Detail)
		}
		if !ok {
			return fmt.Errorf("self-check failed")
		}
		return nil
	}

	if once {
		logWriter.Infof("starting one-pass run (-once)")
		if err := engine.RunOnce(ctx); err != nil {
			return err
		}
		st := engine.Status()
		fmt.Printf("done: total=%d priority1=%d priority2=%d attention=%d\n",
			st.Counts.Total, st.Counts.Priority1, st.Counts.Priority2, st.Counts.Attention)
		return nil
	}

	ui := webui.New(engine, cfg.LogFilePath)
	server := &http.Server{Addr: cfg.HTTPAddr, Handler: ui}
	go func() {
		logWriter.Infof("UI listening on %s", cfg.HTTPAddr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logWriter.Errorf("HTTP server: %v", err)
		}
	}()

	runErr := make(chan error, 1)
	go func() { runErr <- engine.Run(ctx) }()

	select {
	case <-ctx.Done():
	case err := <-runErr:
		if err != nil {
			logWriter.Errorf("engine stopped: %v", err)
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	server.Shutdown(shutdownCtx)
	return nil
}
