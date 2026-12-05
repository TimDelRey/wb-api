// Package ratecontrol implements the adaptive, congestion-control-style
// concurrency limiter described in plan-razrabotki.md section 5a: ramp the
// number of in-flight requests up while WB keeps answering cleanly, and cut
// it back hard the moment a 429/409 signals the real limit was hit —
// rather than hard-coding an assumed request budget.
package ratecontrol

import (
	"sync"
	"time"
)

// Config bounds and tunes one Controller.
type Config struct {
	Start int // initial concurrency
	Min   int // AIMD will never shrink below this
	Max   int // AIMD will never grow above this (safety ceiling)
	// GrowEvery is how many consecutive successes (since the last
	// adjustment, growth or shrink) it takes to add one more slot.
	GrowEvery int
	// DefaultCooldown is used when a throttle response carries no
	// Retry-After/X-Ratelimit-* hint at all.
	DefaultCooldown time.Duration

	// Pacing: a minimum spacing between the *starts* of consecutive
	// requests. WB's marketplace limit is a request-rate limit (observed:
	// ~1 request/second on the training stand), which a concurrency cap
	// alone cannot respect — sending the next request the instant the
	// previous one returns gets a 429 every time, and a few 429s in a row
	// earn a 60s ban. The spacing is learned: widened when WB throttles,
	// probed back down after a clean streak. MaxInterval == 0 disables
	// pacing entirely.
	StartInterval time.Duration
	MinInterval   time.Duration
	MaxInterval   time.Duration
	// ProbeEvery is how many consecutive successes shrink the spacing by
	// 10% (default 30).
	ProbeEvery int
	// BanThreshold: a throttle whose Retry hint is at least this long is
	// a ban/penalty window, not a pace signal — it pauses everything but
	// does not teach the spacing (default 10s).
	BanThreshold time.Duration
}

// Controller is a single AIMD-style concurrency gate plus an achieved-
// throughput counter. Safe for concurrent use.
type Controller struct {
	mu sync.Mutex

	min, max  int
	growEvery int
	defaultCD time.Duration

	limit   int
	current int

	successStreak int
	cooldownUntil time.Time

	interval, minInterval, maxInterval time.Duration
	probeEvery                         int
	banThreshold                       time.Duration
	probeStreak                        int
	nextAllowed                        time.Time

	// successTimes is a small ring of recent successful-completion
	// timestamps, pruned to the last minute, for the "achieved rate"
	// metric shown on the status page.
	successTimes []time.Time
}

// New builds a Controller from Config, filling in a sensible default
// cooldown and grow rate if left zero.
func New(cfg Config) *Controller {
	if cfg.GrowEvery <= 0 {
		cfg.GrowEvery = 5
	}
	if cfg.DefaultCooldown <= 0 {
		cfg.DefaultCooldown = 2 * time.Second
	}
	if cfg.ProbeEvery <= 0 {
		cfg.ProbeEvery = 30
	}
	if cfg.BanThreshold <= 0 {
		cfg.BanThreshold = 10 * time.Second
	}
	interval := cfg.StartInterval
	if interval < cfg.MinInterval {
		interval = cfg.MinInterval
	}
	if cfg.MaxInterval > 0 && interval > cfg.MaxInterval {
		interval = cfg.MaxInterval
	}
	if cfg.MaxInterval <= 0 {
		interval = 0 // pacing disabled
	}
	start := cfg.Start
	if start < cfg.Min {
		start = cfg.Min
	}
	if start > cfg.Max {
		start = cfg.Max
	}
	return &Controller{
		min:       cfg.Min,
		max:       cfg.Max,
		growEvery: cfg.GrowEvery,
		defaultCD: cfg.DefaultCooldown,
		limit:     start,

		interval:     interval,
		minInterval:  cfg.MinInterval,
		maxInterval:  cfg.MaxInterval,
		probeEvery:   cfg.ProbeEvery,
		banThreshold: cfg.BanThreshold,
	}
}

// TryAcquire reserves one in-flight slot if the current limit isn't
// exhausted and no cooldown is in effect. Every successful call must be
// paired with exactly one Release.
func (c *Controller) TryAcquire(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Before(c.cooldownUntil) {
		return false
	}
	if now.Before(c.nextAllowed) {
		return false
	}
	if c.current >= c.limit {
		return false
	}
	c.current++
	if c.interval > 0 {
		c.nextAllowed = now.Add(c.interval)
	}
	return true
}

// Release frees a slot acquired by TryAcquire.
func (c *Controller) Release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current > 0 {
		c.current--
	}
}

// OnSuccess records a successful completion: additive increase bookkeeping
// and the achieved-rate counter. Call this once per 2xx response, after
// Release (or before — order relative to Release doesn't matter).
func (c *Controller) OnSuccess(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.successTimes = append(c.successTimes, now)
	c.pruneLocked(now)

	c.probeStreak++
	if c.interval > c.minInterval && c.probeStreak >= c.probeEvery {
		c.probeStreak = 0
		c.interval = c.interval * 9 / 10
		if c.interval < c.minInterval {
			c.interval = c.minInterval
		}
	}

	c.successStreak++
	if c.successStreak >= c.growEvery {
		c.successStreak = 0
		if c.limit < c.max {
			c.limit++
		}
	}
}

// OnThrottled records a 429/409 (or any other explicit rate-limit signal):
// multiplicative decrease of the concurrency limit, and a cooldown window
// before any new request is allowed to start, honoring the server's
// Retry-After/X-Ratelimit-* hint when retryAfter > 0.
func (c *Controller) OnThrottled(now time.Time, retryAfter time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.successStreak = 0
	c.probeStreak = 0
	if c.maxInterval > 0 && retryAfter < c.banThreshold {
		// Teach the spacing: at least the server's own hint (plus a small
		// margin for jitter) and at least 25% wider than what just failed.
		widened := c.interval * 5 / 4
		if hint := retryAfter + 100*time.Millisecond; hint > widened && retryAfter > 0 {
			widened = hint
		}
		if widened > c.maxInterval {
			widened = c.maxInterval
		}
		c.interval = widened
	}
	c.limit = c.limit / 2
	if c.limit < c.min {
		c.limit = c.min
	}

	cd := retryAfter
	if cd <= 0 {
		cd = c.defaultCD
	}
	until := now.Add(cd)
	if until.After(c.cooldownUntil) {
		c.cooldownUntil = until
	}
}

// Limit returns the current concurrency ceiling.
func (c *Controller) Limit() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.limit
}

// Interval returns the current minimum spacing between request starts
// (0 when pacing is disabled).
func (c *Controller) Interval() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.interval
}

// CooldownUntil returns when the current backoff window ends (zero value
// if none is in effect).
func (c *Controller) CooldownUntil() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cooldownUntil
}

// AchievedPerMinute returns how many successes were recorded in the minute
// up to now — the "real observed throughput" metric plan 5a asks the
// status page to show.
func (c *Controller) AchievedPerMinute(now time.Time) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(now)
	return float64(len(c.successTimes))
}

// pruneLocked drops success timestamps older than one minute. Caller must
// hold c.mu.
func (c *Controller) pruneLocked(now time.Time) {
	cutoff := now.Add(-time.Minute)
	i := 0
	for i < len(c.successTimes) && c.successTimes[i].Before(cutoff) {
		i++
	}
	if i > 0 {
		c.successTimes = append([]time.Time(nil), c.successTimes[i:]...)
	}
}
