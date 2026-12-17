package auth

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// claudeWeeklyWindow is the length of Claude's 7-day usage window. It is used to roll a
// stale observed reset time forward when no fresh response has refreshed it yet.
const claudeWeeklyWindow = 7 * 24 * time.Hour

// ResetAwareSelector routes each request so that Claude allowance which is about to expire
// is spent first, and so that a fresh 5-hour window is kept in reserve for when the current
// one runs out. That keeps work going without a pause for as long as possible.
//
// Among the eligible credentials (after cooldown, disabled and priority filtering, exactly as
// the built-in selectors do it), Claude credentials are ranked:
//
//  1. A credential whose 5-hour window is running beats one whose window is not. Starting a
//     second window early would make both run out at about the same time; keeping the
//     others idle means a full window is ready when this one hits its limit.
//  2. Between running windows, the one that ends soonest wins: its leftover is lost at reset.
//  3. Between idle credentials (a new window will start either way), one with no quota
//     observation yet wins, so its reset times are learned; then the one whose weekly window
//     resets soonest, so weekly allowance that expires first is used first.
//  4. The credential ID breaks ties.
//
// Credentials of other providers use round-robin. Reset times come from the
// anthropic-ratelimit-unified-5h-reset and -7d-reset headers that the proxy records from
// every Claude response (Auth.Quota.Signals). A credential at its limit is in cooldown and
// not eligible, so traffic moves on by itself and comes back when the cooldown ends.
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
	if picked := pickResetAware(available, now); picked != nil {
		return picked, nil
	}
	return s.fallback.Pick(ctx, provider, model, opts, auths)
}

// resetAwareRank is what pickResetAware knows about one Claude credential.
type resetAwareRank struct {
	auth *Auth
	// running reports a 5-hour window that has not ended yet; fiveHourReset is its end.
	running       bool
	fiveHourReset time.Time
	// observed reports any quota snapshot; weeklyKnown and weeklyReset describe the 7-day window.
	observed    bool
	weeklyKnown bool
	weeklyReset time.Time
}

func newResetAwareRank(auth *Auth, now time.Time) resetAwareRank {
	rank := resetAwareRank{auth: auth}
	signals := auth.Quota.Signals
	rank.observed = !auth.Quota.ObservedAt.IsZero() && len(signals) > 0
	if !rank.observed {
		return rank
	}
	if reset, ok := claudeWindowResetAt(signals, "5h"); ok && reset.After(now) {
		rank.running = true
		rank.fiveHourReset = reset
	}
	rank.weeklyReset, rank.weeklyKnown = claudeWeeklyResetAt(signals, now)
	return rank
}

// before reports whether a is preferred over b; see ResetAwareSelector for the rules.
func (a resetAwareRank) before(b resetAwareRank) bool {
	if a.running != b.running {
		return a.running
	}
	if a.running {
		if !a.fiveHourReset.Equal(b.fiveHourReset) {
			return a.fiveHourReset.Before(b.fiveHourReset)
		}
	} else {
		if a.observed != b.observed {
			return !a.observed
		}
		if a.weeklyKnown != b.weeklyKnown {
			return a.weeklyKnown
		}
		if a.weeklyKnown && !a.weeklyReset.Equal(b.weeklyReset) {
			return a.weeklyReset.Before(b.weeklyReset)
		}
	}
	return a.auth.ID < b.auth.ID
}

// pickResetAware returns the preferred Claude credential, or nil when there is none (the
// caller then falls back to round-robin).
func pickResetAware(available []*Auth, now time.Time) *Auth {
	var best *resetAwareRank
	for _, candidate := range available {
		if candidate == nil || executorKeyFromAuth(candidate) != "claude" {
			continue
		}
		rank := newResetAwareRank(candidate, now)
		if best == nil || rank.before(*best) {
			best = &rank
		}
	}
	if best == nil {
		return nil
	}
	return best.auth
}

// claudeWindowResetAt reads the raw reset time of one named window ("5h", "7d", ...) from an
// observed Claude rate-limit snapshot.
func claudeWindowResetAt(signals map[string]string, window string) (time.Time, bool) {
	want := "anthropic-ratelimit-unified-" + window + "-reset"
	for key, value := range signals {
		if strings.EqualFold(strings.TrimSpace(key), want) {
			return parseResetTimestamp(value)
		}
	}
	return time.Time{}, false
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
