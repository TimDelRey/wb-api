package ratecontrol

import (
	"sync"
	"testing"
	"time"
)

func TestNew_StartsAtGivenLimit(t *testing.T) {
	c := New(Config{Start: 2, Min: 1, Max: 64, GrowEvery: 5})
	if c.Limit() != 2 {
		t.Fatalf("Limit() = %d, want 2", c.Limit())
	}
}

func TestTryAcquire_RespectsLimit(t *testing.T) {
	c := New(Config{Start: 2, Min: 1, Max: 64, GrowEvery: 5})
	now := time.Now()
	if !c.TryAcquire(now) {
		t.Fatal("1st acquire should succeed")
	}
	if !c.TryAcquire(now) {
		t.Fatal("2nd acquire should succeed (limit is 2)")
	}
	if c.TryAcquire(now) {
		t.Fatal("3rd acquire should fail: limit is 2 and both slots are taken")
	}
	c.Release()
	if !c.TryAcquire(now) {
		t.Fatal("acquire should succeed again after a Release")
	}
}

func TestOnSuccess_GrowsLimitEveryNSuccesses_CappedAtMax(t *testing.T) {
	c := New(Config{Start: 2, Min: 1, Max: 3, GrowEvery: 2})
	now := time.Now()
	c.OnSuccess(now)
	if c.Limit() != 2 {
		t.Fatalf("Limit() = %d, want still 2 after 1 success (grows every 2)", c.Limit())
	}
	c.OnSuccess(now)
	if c.Limit() != 3 {
		t.Fatalf("Limit() = %d, want 3 after 2 successes", c.Limit())
	}
	// Keep succeeding: must never exceed Max.
	for i := 0; i < 20; i++ {
		c.OnSuccess(now)
	}
	if c.Limit() != 3 {
		t.Fatalf("Limit() = %d, must not exceed Max=3", c.Limit())
	}
}

func TestOnThrottled_HalvesLimit_FlooredAtMin(t *testing.T) {
	c := New(Config{Start: 8, Min: 2, Max: 64, GrowEvery: 1})
	now := time.Now()
	c.OnThrottled(now, 0)
	if c.Limit() != 4 {
		t.Fatalf("Limit() = %d, want 4 (halved from 8)", c.Limit())
	}
	c.OnThrottled(now, 0)
	if c.Limit() != 2 {
		t.Fatalf("Limit() = %d, want 2 (halved from 4)", c.Limit())
	}
	c.OnThrottled(now, 0) // would halve to 1, but Min is 2
	if c.Limit() != 2 {
		t.Fatalf("Limit() = %d, must not go below Min=2", c.Limit())
	}
}

func TestOnThrottled_SetsCooldownRespectingRetryAfter(t *testing.T) {
	c := New(Config{Start: 8, Min: 1, Max: 64, GrowEvery: 1})
	now := time.Now()
	c.OnThrottled(now, 3*time.Second)

	if c.TryAcquire(now.Add(time.Second)) {
		t.Fatal("TryAcquire should be refused during the cooldown window")
	}
	if !c.TryAcquire(now.Add(4 * time.Second)) {
		t.Fatal("TryAcquire should succeed once the cooldown has elapsed")
	}
}

func TestOnThrottled_NoRetryAfter_StillAppliesSomeBackoff(t *testing.T) {
	c := New(Config{Start: 8, Min: 1, Max: 64, GrowEvery: 1})
	now := time.Now()
	c.OnThrottled(now, 0)
	if c.CooldownUntil().Before(now) {
		t.Fatal("expected some default cooldown even with no Retry-After hint")
	}
}

func TestSuccessStreak_ResetsAfterThrottle(t *testing.T) {
	// Growth should restart counting from zero after a throttle event,
	// not resume a streak that was accumulated before the slowdown.
	c := New(Config{Start: 8, Min: 1, Max: 64, GrowEvery: 2})
	now := time.Now()
	c.OnSuccess(now) // streak=1
	c.OnThrottled(now, 0)
	limitAfterThrottle := c.Limit()
	c.OnSuccess(now) // if streak carried over, this alone would grow the limit
	if c.Limit() != limitAfterThrottle {
		t.Fatalf("Limit() = %d, want unchanged (%d): streak must reset on throttle", c.Limit(), limitAfterThrottle)
	}
}

func TestAchievedPerMinute_CountsRecentSuccessesOnly(t *testing.T) {
	c := New(Config{Start: 8, Min: 1, Max: 64, GrowEvery: 1000})
	base := time.Now()
	for i := 0; i < 5; i++ {
		c.OnSuccess(base)
	}
	// Old successes age out of the one-minute window.
	for i := 0; i < 3; i++ {
		c.OnSuccess(base.Add(90 * time.Second))
	}
	rate := c.AchievedPerMinute(base.Add(90 * time.Second))
	if rate != 3 {
		t.Fatalf("AchievedPerMinute = %v, want 3 (the 5 early successes should have aged out)", rate)
	}
}

func TestConcurrentAcquireRelease_NoRace(t *testing.T) {
	c := New(Config{Start: 4, Min: 1, Max: 16, GrowEvery: 3})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				now := time.Now()
				if c.TryAcquire(now) {
					if j%7 == 0 {
						c.OnThrottled(now, 0)
					} else {
						c.OnSuccess(now)
					}
					c.Release()
				}
				_ = c.AchievedPerMinute(now)
				_ = c.CooldownUntil()
			}
		}()
	}
	wg.Wait()
	if c.Limit() < 1 {
		t.Fatalf("Limit() = %d, must stay >= Min", c.Limit())
	}
}

// --- pacing (minimum spacing between request starts) ---

func paced() *Controller {
	return New(Config{
		Start: 4, Min: 1, Max: 8, GrowEvery: 1000,
		StartInterval: time.Second, MinInterval: 200 * time.Millisecond, MaxInterval: 10 * time.Second,
		ProbeEvery: 3, BanThreshold: 10 * time.Second,
	})
}

func TestPacing_SpacesRequestStarts(t *testing.T) {
	c := paced()
	t0 := time.Now()
	if !c.TryAcquire(t0) {
		t.Fatal("first acquire should succeed")
	}
	c.Release()
	if c.TryAcquire(t0.Add(500 * time.Millisecond)) {
		t.Fatal("second acquire 500ms later must wait: spacing is 1s")
	}
	if !c.TryAcquire(t0.Add(time.Second)) {
		t.Fatal("acquire after the spacing elapsed should succeed")
	}
}

func TestPacing_DisabledWhenIntervalsZero(t *testing.T) {
	c := New(Config{Start: 4, Min: 1, Max: 8})
	t0 := time.Now()
	for i := 0; i < 4; i++ {
		if !c.TryAcquire(t0) {
			t.Fatalf("acquire %d should succeed with pacing disabled", i)
		}
	}
	if c.Interval() != 0 {
		t.Errorf("Interval() = %v, want 0", c.Interval())
	}
}

func TestPacing_ShortThrottleWidensIntervalAboveServerHint(t *testing.T) {
	c := New(Config{
		Start: 2, Min: 1, Max: 8,
		StartInterval: 200 * time.Millisecond, MinInterval: 100 * time.Millisecond, MaxInterval: 10 * time.Second,
		BanThreshold: 10 * time.Second,
	})
	c.OnThrottled(time.Now(), time.Second) // "retry in 1s"
	if got := c.Interval(); got < time.Second {
		t.Fatalf("Interval() = %v, want >= the server's 1s hint", got)
	}
}

func TestPacing_BanLengthRetryDoesNotWidenInterval(t *testing.T) {
	c := paced()
	before := c.Interval()
	now := time.Now()
	c.OnThrottled(now, 60*time.Second)
	if c.Interval() != before {
		t.Errorf("Interval() = %v, want unchanged %v: a 60s ban is a pause, not a pace signal", c.Interval(), before)
	}
	if !c.CooldownUntil().After(now.Add(59 * time.Second)) {
		t.Errorf("CooldownUntil = %v, want ~60s ahead", c.CooldownUntil())
	}
}

func TestPacing_IntervalWidenedIsCappedAtMax(t *testing.T) {
	c := New(Config{
		Start: 2, Min: 1, Max: 8,
		StartInterval: time.Second, MinInterval: 100 * time.Millisecond, MaxInterval: 3 * time.Second,
		BanThreshold: 30 * time.Second,
	})
	for i := 0; i < 20; i++ {
		c.OnThrottled(time.Now(), 5*time.Second)
	}
	if c.Interval() != 3*time.Second {
		t.Errorf("Interval() = %v, want capped at 3s", c.Interval())
	}
}

func TestPacing_ProbesDownAfterCleanStreak_FlooredAtMin(t *testing.T) {
	c := paced() // ProbeEvery 3, start 1s, min 200ms
	now := time.Now()
	for i := 0; i < 3; i++ {
		c.OnSuccess(now)
	}
	if got := c.Interval(); got >= time.Second {
		t.Fatalf("Interval() = %v, want shorter than 1s after a clean streak", got)
	}
	for i := 0; i < 600; i++ {
		c.OnSuccess(now)
	}
	if got := c.Interval(); got != 200*time.Millisecond {
		t.Errorf("Interval() = %v, want floored at 200ms", got)
	}
}

func TestPacing_ThrottleResetsProbeStreak(t *testing.T) {
	c := paced()
	now := time.Now()
	c.OnSuccess(now)
	c.OnSuccess(now)
	c.OnThrottled(now, time.Second) // streak broken
	w := c.Interval()
	c.OnSuccess(now) // 1st of a fresh streak: must not shrink yet
	if c.Interval() != w {
		t.Errorf("Interval() shrank to %v right after a throttle; streak should have reset", c.Interval())
	}
}
