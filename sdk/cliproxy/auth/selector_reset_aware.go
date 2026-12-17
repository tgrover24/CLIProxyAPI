package auth

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// claudeWeeklyWindow is the length of Claude's 7-day usage window. It is used to roll a
// stale observed reset time forward when no fresh response has refreshed it yet.
const claudeWeeklyWindow = 7 * 24 * time.Hour

// ResetAwareSelector routes each request to the credential whose weekly usage window
// resets soonest, so allowance that is about to expire is spent before allowance that
// will still be there next week.
//
// The order of preference among the eligible credentials (after cooldown, disabled and
// priority filtering, exactly as the built-in selectors do it) is:
//
//  1. Claude credentials with no quota observation yet, so one request learns their
//     reset time (lowest ID first).
//  2. Claude credentials with a known weekly reset, soonest reset first (ID breaks ties).
//  3. Everything else, through round-robin.
//
// The reset time comes from the anthropic-ratelimit-unified-7d-reset header that the
// proxy already records from every Claude response (Auth.Quota.Signals). Credentials that
// are rate-limited are in cooldown and are not eligible, so traffic moves to the next
// credential by itself and comes back when the cooldown ends.
type ResetAwareSelector struct {
	fallback RoundRobinSelector
	// nowFunc is replaced in tests; nil means time.Now.
	nowFunc func() time.Time
}

// Pick implements Selector.
func (s *ResetAwareSelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	if isAntigravityPromptCacheKeepalive(provider, auths, opts) {
		return nil, unboundKeepaliveError()
	}
	now := time.Now()
	if s.nowFunc != nil {
		now = s.nowFunc()
	}
	available, err := getSelectorAvailableAuths(ctx, auths, provider, model, now)
	if err != nil {
		return nil, err
	}
	available = preferCodexWebsocketAuths(ctx, provider, available)
	if picked := pickSoonestWeeklyReset(available, now); picked != nil {
		return picked, nil
	}
	return s.fallback.Pick(ctx, provider, model, opts, auths)
}

// pickSoonestWeeklyReset returns the preferred credential, or nil when no candidate
// carries Claude weekly-window information (the caller then falls back to round-robin).
func pickSoonestWeeklyReset(available []*Auth, now time.Time) *Auth {
	var probes []*Auth
	var best *Auth
	var bestReset time.Time
	for _, candidate := range available {
		if candidate == nil || executorKeyFromAuth(candidate) != "claude" {
			continue
		}
		if candidate.Quota.ObservedAt.IsZero() || len(candidate.Quota.Signals) == 0 {
			probes = append(probes, candidate)
			continue
		}
		reset, ok := claudeWeeklyResetAt(candidate.Quota.Signals, now)
		if !ok {
			continue
		}
		if best == nil || reset.Before(bestReset) || (reset.Equal(bestReset) && candidate.ID < best.ID) {
			best = candidate
			bestReset = reset
		}
	}
	if len(probes) > 0 {
		sort.Slice(probes, func(i, j int) bool { return probes[i].ID < probes[j].ID })
		return probes[0]
	}
	return best
}

// claudeWeeklyResetAt reads the weekly window reset time from an observed Claude
// rate-limit snapshot. The account-wide "7d" window is used when present; otherwise the
// earliest model-family 7-day window (such as "7d_fable"). Overage windows are ignored.
// A reset time that has already passed is rolled forward by whole weeks, because the
// snapshot is only refreshed when the credential serves a request.
func claudeWeeklyResetAt(signals map[string]string, now time.Time) (time.Time, bool) {
	var familyReset time.Time
	familyFound := false
	for key, value := range signals {
		lower := strings.ToLower(strings.TrimSpace(key))
		window, ok := strings.CutPrefix(lower, "anthropic-ratelimit-unified-")
		if !ok {
			continue
		}
		window, ok = strings.CutSuffix(window, "-reset")
		if !ok {
			continue
		}
		reset, ok := parseResetTimestamp(value)
		if !ok {
			continue
		}
		switch {
		case window == "7d":
			return rollForward(reset, now, claudeWeeklyWindow), true
		case window == "7d_oi":
			// Overage-included window: spending against it is not "use it or lose it".
		case strings.HasPrefix(window, "7d_"):
			if !familyFound || reset.Before(familyReset) {
				familyReset = reset
				familyFound = true
			}
		}
	}
	if !familyFound {
		return time.Time{}, false
	}
	return rollForward(familyReset, now, claudeWeeklyWindow), true
}

func rollForward(reset, now time.Time, period time.Duration) time.Time {
	if reset.After(now) || period <= 0 {
		return reset
	}
	periods := now.Sub(reset)/period + 1
	return reset.Add(periods * period)
}

// parseResetTimestamp accepts Unix seconds (integer or fractional), RFC 3339 and HTTP dates.
func parseResetTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if sec, errParse := strconv.ParseFloat(raw, 64); errParse == nil {
		if sec <= 0 {
			return time.Time{}, false
		}
		whole := int64(sec)
		return time.Unix(whole, int64((sec-float64(whole))*1e9)), true
	}
	if t, errParse := time.Parse(time.RFC3339, raw); errParse == nil {
		return t, true
	}
	if t, errParse := http.ParseTime(raw); errParse == nil {
		return t, true
	}
	return time.Time{}, false
}
