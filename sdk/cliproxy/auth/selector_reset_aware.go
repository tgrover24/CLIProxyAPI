package auth

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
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
//
// The proxy keeps those headers in memory only. With a state path, the selector also keeps
// the last reset times of each Claude credential in a small file, so a restart does not
// forget them. Each change of the chosen Claude credential is logged with its reason.
type ResetAwareSelector struct {
	fallback RoundRobinSelector
	// nowFunc is replaced in tests; nil means time.Now.
	nowFunc func() time.Time
	// statePath is the file that keeps reset times across restarts; empty keeps them in memory.
	statePath string

	mu         sync.Mutex
	loaded     bool
	remembered map[string]rememberedResets
	lastPickID string
	lastServed *ResetAwareServed
}

// rememberedResets is what the state file keeps for one credential: when its windows were
// observed, and their reset (and utilization) headers.
type rememberedResets struct {
	ObservedAt time.Time         `json:"observed_at"`
	Resets     map[string]string `json:"resets"`
}

// resetAwareStateFile is the state file name. It is kept in the auth directory and does not
// end in .json, so the auth watcher does not take it for a credential.
const resetAwareStateFile = "reset-aware.state"

// forgetResetsAfter drops remembered reset times this old: both windows have rolled by then.
const forgetResetsAfter = 8 * 24 * time.Hour

// NewResetAwareSelector returns a reset-aware selector that keeps reset times in
// <stateDir>/reset-aware.state. An empty stateDir keeps them in memory only.
func NewResetAwareSelector(stateDir string) *ResetAwareSelector {
	s := &ResetAwareSelector{}
	if strings.TrimSpace(stateDir) != "" {
		s.statePath = filepath.Join(stateDir, resetAwareStateFile)
	}
	return s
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
	if picked := s.pick(available, now); picked != nil {
		return picked, nil
	}
	return s.fallback.Pick(ctx, provider, model, opts, auths)
}

// pick ranks the Claude candidates, filling in remembered reset times for credentials that
// have not answered since the last restart, and records what it learns.
func (s *ResetAwareSelector) pick(available []*Auth, now time.Time) *Auth {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	changed := false
	var best *resetAwareRank
	for _, candidate := range available {
		if candidate == nil || executorKeyFromAuth(candidate) != "claude" {
			continue
		}
		observedAt, signals, observedChange := s.observeLocked(candidate)
		changed = changed || observedChange
		rank := newResetAwareRank(candidate, observedAt, signals, now)
		if best == nil || rank.before(*best) {
			best = &rank
		}
	}
	if changed {
		s.saveLocked(now)
	}
	if best == nil {
		return nil
	}
	if best.auth.ID != s.lastPickID {
		s.lastPickID = best.auth.ID
		log.Infof("reset-aware: now using %s (%s)", best.auth.ID, best.reason())
	}
	return best.auth
}

// observeLocked returns the newest known window observation of a Claude credential: its live
// response headers or the remembered (or polled) reset times, whichever is newer. A newer
// live observation is remembered; changed reports whether its reset times differ.
func (s *ResetAwareSelector) observeLocked(auth *Auth) (time.Time, map[string]string, bool) {
	observedAt, signals := auth.Quota.ObservedAt, auth.Quota.Signals
	r, known := s.remembered[auth.ID]
	if !observedAt.IsZero() && len(signals) > 0 && (!known || observedAt.After(r.ObservedAt)) {
		return observedAt, signals, s.rememberLocked(auth.ID, observedAt, signals)
	}
	if known {
		return r.ObservedAt, r.Resets, false
	}
	return observedAt, signals, false
}

// OnResult records which Claude credential served the last successful request. The manager
// calls it for every execution result.
func (s *ResetAwareSelector) OnResult(res Result) {
	if s == nil || res.AuthID == "" || !res.Success || res.stateOnly || isCountTokensResult(res) ||
		!strings.EqualFold(strings.TrimSpace(res.Provider), "claude") {
		return
	}
	now := time.Now()
	if s.nowFunc != nil {
		now = s.nowFunc()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastServed = &ResetAwareServed{ID: res.AuthID, Model: res.Model, At: now}
}

// RecordUsage stores reset times read from the credential's usage endpoint (see
// ClaudeUsageResets), which covers credentials that have not served a request through the
// proxy and usage made outside it. It reports whether anything changed.
func (s *ResetAwareSelector) RecordUsage(authID string, observedAt time.Time, resets map[string]string) bool {
	if s == nil || authID == "" || len(resets) == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	if r, ok := s.remembered[authID]; ok && r.ObservedAt.After(observedAt) {
		return false
	}
	if !s.rememberLocked(authID, observedAt, resets) {
		return false
	}
	s.saveLocked(observedAt)
	return true
}

// UnwrapResetAwareSelector returns the reset-aware selector inside selector, if any.
func UnwrapResetAwareSelector(selector Selector) *ResetAwareSelector {
	switch typed := selector.(type) {
	case *ResetAwareSelector:
		return typed
	case *SessionAffinitySelector:
		if typed != nil {
			return UnwrapResetAwareSelector(typed.fallback)
		}
	}
	return nil
}

// ClaudeUsageResets converts a response of Anthropic's OAuth usage endpoint
// (https://api.anthropic.com/api/oauth/usage) into the reset headers the selector ranks
// by, plus utilization headers (a fraction, as in responses) for the status report. A window
// without resets_at (not running) has no reset header.
func ClaudeUsageResets(body []byte) (map[string]string, error) {
	type window struct {
		ResetsAt    string   `json:"resets_at"`
		Utilization *float64 `json:"utilization"`
	}
	var usage struct {
		FiveHour *window `json:"five_hour"`
		SevenDay *window `json:"seven_day"`
	}
	if errDecode := json.Unmarshal(body, &usage); errDecode != nil {
		return nil, fmt.Errorf("decode claude usage: %w", errDecode)
	}
	resets := make(map[string]string, 4)
	add := func(name string, w *window) {
		if w == nil {
			return
		}
		if t, ok := parseResetTimestamp(w.ResetsAt); ok {
			resets["anthropic-ratelimit-unified-"+name+"-reset"] = strconv.FormatInt(t.Unix(), 10)
		}
		if w.Utilization != nil {
			// The usage endpoint reports percent; response headers report a fraction.
			resets["anthropic-ratelimit-unified-"+name+"-utilization"] = strconv.FormatFloat(*w.Utilization/100, 'f', -1, 64)
		}
	}
	add("5h", usage.FiveHour)
	add("7d", usage.SevenDay)
	return resets, nil
}

// windowSignals keeps the reset headers of a Claude rate-limit snapshot, and with
// utilization also its utilization headers.
func windowSignals(signals map[string]string, utilization bool) map[string]string {
	out := make(map[string]string)
	for key, value := range signals {
		lower := strings.ToLower(strings.TrimSpace(key))
		if !strings.HasPrefix(lower, "anthropic-ratelimit-unified-") {
			continue
		}
		if strings.HasSuffix(lower, "-reset") || (utilization && strings.HasSuffix(lower, "-utilization")) {
			out[lower] = value
		}
	}
	return out
}

// rememberLocked stores the reset times of a fresh observation and reports whether any of
// them changed (the observation time alone does not count, so the file is rewritten only
// when a window rolls over).
func (s *ResetAwareSelector) rememberLocked(id string, observedAt time.Time, signals map[string]string) bool {
	kept := windowSignals(signals, true)
	if len(windowSignals(kept, false)) == 0 {
		return false
	}
	if s.remembered == nil {
		s.remembered = make(map[string]rememberedResets)
	}
	previous, ok := s.remembered[id]
	s.remembered[id] = rememberedResets{ObservedAt: observedAt, Resets: kept}
	return !ok || !maps.Equal(windowSignals(previous.Resets, false), windowSignals(kept, false))
}

func (s *ResetAwareSelector) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.statePath == "" {
		return
	}
	raw, errRead := os.ReadFile(s.statePath)
	if errRead != nil {
		if !os.IsNotExist(errRead) {
			log.Warnf("reset-aware: cannot read %s: %v", s.statePath, errRead)
		}
		return
	}
	var stored map[string]rememberedResets
	if errDecode := json.Unmarshal(raw, &stored); errDecode != nil {
		log.Warnf("reset-aware: ignoring unreadable %s: %v", s.statePath, errDecode)
		return
	}
	if s.remembered == nil {
		s.remembered = make(map[string]rememberedResets, len(stored))
	}
	for id, r := range stored {
		if _, known := s.remembered[id]; !known && len(r.Resets) > 0 {
			s.remembered[id] = r
		}
	}
	log.Infof("reset-aware: loaded reset times of %d credential(s) from %s", len(stored), s.statePath)
}

// saveLocked writes the remembered reset times atomically. Failures are logged and leave
// routing unaffected.
func (s *ResetAwareSelector) saveLocked(now time.Time) {
	if s.statePath == "" {
		return
	}
	for id, r := range s.remembered {
		if now.Sub(r.ObservedAt) > forgetResetsAfter {
			delete(s.remembered, id)
		}
	}
	raw, errEncode := json.Marshal(s.remembered)
	if errEncode != nil {
		log.Warnf("reset-aware: cannot encode reset times: %v", errEncode)
		return
	}
	tmp := s.statePath + ".tmp"
	if errWrite := os.WriteFile(tmp, raw, 0o600); errWrite != nil {
		log.Warnf("reset-aware: cannot write %s: %v", tmp, errWrite)
		return
	}
	if errRename := os.Rename(tmp, s.statePath); errRename != nil {
		log.Warnf("reset-aware: cannot replace %s: %v", s.statePath, errRename)
		_ = os.Remove(tmp)
	}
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

func newResetAwareRank(auth *Auth, observedAt time.Time, signals map[string]string, now time.Time) resetAwareRank {
	rank := resetAwareRank{auth: auth}
	rank.observed = !observedAt.IsZero() && len(signals) > 0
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

// reason explains in plain words why this credential was chosen, for the log.
func (a resetAwareRank) reason() string {
	const layout = "Mon 15:04"
	switch {
	case a.running:
		return fmt.Sprintf("its 5-hour window is running and ends %s", a.fiveHourReset.Local().Format(layout))
	case !a.observed:
		return "no reset times known yet; this request learns them"
	case a.weeklyKnown:
		return fmt.Sprintf("starting a new 5-hour window; its weekly limit resets %s, soonest of the idle accounts", a.weeklyReset.Local().Format(layout))
	default:
		return "starting a new 5-hour window"
	}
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
