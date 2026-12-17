package auth

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func claudeAuthWithWeeklyReset(id string, observedAt, reset time.Time) *Auth {
	return &Auth{
		ID:       id,
		Provider: "claude",
		Quota: QuotaState{
			ObservedAt: observedAt,
			Signals: map[string]string{
				"Anthropic-Ratelimit-Unified-7d-Reset":       strconv.FormatInt(reset.Unix(), 10),
				"Anthropic-Ratelimit-Unified-7d-Status":      "allowed",
				"Anthropic-Ratelimit-Unified-7d-Utilization": "0.4",
			},
		},
	}
}

func pickWithResetAware(t *testing.T, now time.Time, model string, auths ...*Auth) *Auth {
	t.Helper()
	selector := &ResetAwareSelector{nowFunc: func() time.Time { return now }}
	got, err := selector.Pick(context.Background(), "claude", model, cliproxyexecutor.Options{}, auths)
	if err != nil {
		t.Fatalf("Pick() error = %v", err)
	}
	if got == nil {
		t.Fatalf("Pick() auth = nil")
	}
	return got
}

func TestResetAwareSelectorPick_SoonestWeeklyResetWins(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	observed := now.Add(-time.Minute)
	work := claudeAuthWithWeeklyReset("a-work", observed, now.Add(4*24*time.Hour))
	personal := claudeAuthWithWeeklyReset("b-personal", observed, now.Add(26*time.Hour))

	for i := 0; i < 3; i++ {
		if got := pickWithResetAware(t, now, "", work, personal); got.ID != "b-personal" {
			t.Fatalf("pick %d = %q, want b-personal (resets first)", i, got.ID)
		}
	}
}

func TestResetAwareSelectorPick_UnobservedCredentialIsProbedFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	known := claudeAuthWithWeeklyReset("a-known", now.Add(-time.Minute), now.Add(time.Hour))
	fresh := &Auth{ID: "b-fresh", Provider: "claude"}

	if got := pickWithResetAware(t, now, "", known, fresh); got.ID != "b-fresh" {
		t.Fatalf("Pick() = %q, want b-fresh (no reset time learned yet)", got.ID)
	}
}

func TestResetAwareSelectorPick_SkipsCredentialInCooldown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	model := "claude-test"
	soon := claudeAuthWithWeeklyReset("a-soon", now.Add(-time.Minute), now.Add(time.Hour))
	soon.ModelStates = map[string]*ModelState{
		model: {
			Status:         StatusActive,
			Unavailable:    true,
			NextRetryAfter: now.Add(30 * time.Minute),
			Quota:          QuotaState{Exceeded: true},
		},
	}
	later := claudeAuthWithWeeklyReset("b-later", now.Add(-time.Minute), now.Add(5*24*time.Hour))

	if got := pickWithResetAware(t, now, model, soon, later); got.ID != "b-later" {
		t.Fatalf("Pick() = %q, want b-later (a-soon is rate-limited)", got.ID)
	}
}

func TestResetAwareSelectorPick_RespectsPriority(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	soonLow := claudeAuthWithWeeklyReset("a-soon-low", now.Add(-time.Minute), now.Add(time.Hour))
	soonLow.Attributes = map[string]string{"priority": "0"}
	laterHigh := claudeAuthWithWeeklyReset("b-later-high", now.Add(-time.Minute), now.Add(5*24*time.Hour))
	laterHigh.Attributes = map[string]string{"priority": "10"}

	if got := pickWithResetAware(t, now, "", soonLow, laterHigh); got.ID != "b-later-high" {
		t.Fatalf("Pick() = %q, want b-later-high (higher priority tier)", got.ID)
	}
}

func TestResetAwareSelectorPick_FallsBackToRoundRobinWithoutResetData(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	auths := []*Auth{{ID: "a", Provider: "gemini"}, {ID: "b", Provider: "gemini"}}
	selector := &ResetAwareSelector{nowFunc: func() time.Time { return now }}

	seen := map[string]bool{}
	for i := 0; i < 4; i++ {
		got, err := selector.Pick(context.Background(), "gemini", "", cliproxyexecutor.Options{}, auths)
		if err != nil {
			t.Fatalf("Pick() error = %v", err)
		}
		seen[got.ID] = true
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("round-robin fallback visited %v, want both a and b", seen)
	}
}

func TestClaudeWeeklyResetAt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	unix := func(ts time.Time) string { return strconv.FormatInt(ts.Unix(), 10) }

	tests := []struct {
		name    string
		signals map[string]string
		want    time.Time
		wantOK  bool
	}{
		{
			name:    "account-wide window",
			signals: map[string]string{"Anthropic-Ratelimit-Unified-7d-Reset": unix(now.Add(48 * time.Hour))},
			want:    now.Add(48 * time.Hour),
			wantOK:  true,
		},
		{
			name: "account-wide window wins over model family",
			signals: map[string]string{
				"Anthropic-Ratelimit-Unified-7d-Reset":       unix(now.Add(48 * time.Hour)),
				"Anthropic-Ratelimit-Unified-7d_fable-Reset": unix(now.Add(2 * time.Hour)),
			},
			want:   now.Add(48 * time.Hour),
			wantOK: true,
		},
		{
			name: "earliest model family when no account-wide window",
			signals: map[string]string{
				"Anthropic-Ratelimit-Unified-7d_fable-Reset":  unix(now.Add(30 * time.Hour)),
				"Anthropic-Ratelimit-Unified-7d_sonnet-Reset": unix(now.Add(10 * time.Hour)),
			},
			want:   now.Add(10 * time.Hour),
			wantOK: true,
		},
		{
			name:    "overage window ignored",
			signals: map[string]string{"Anthropic-Ratelimit-Unified-7d_oi-Reset": unix(now.Add(time.Hour))},
			wantOK:  false,
		},
		{
			name:    "five hour window alone is not weekly",
			signals: map[string]string{"Anthropic-Ratelimit-Unified-5h-Reset": unix(now.Add(time.Hour))},
			wantOK:  false,
		},
		{
			name:    "stale reset rolls forward a week",
			signals: map[string]string{"Anthropic-Ratelimit-Unified-7d-Reset": unix(now.Add(-time.Hour))},
			want:    now.Add(-time.Hour + claudeWeeklyWindow),
			wantOK:  true,
		},
		{
			name:    "lower-case key and RFC 3339 value",
			signals: map[string]string{"anthropic-ratelimit-unified-7d-reset": now.Add(3 * time.Hour).Format(time.RFC3339)},
			want:    now.Add(3 * time.Hour),
			wantOK:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := claudeWeeklyResetAt(tt.signals, now)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && !got.Equal(tt.want) {
				t.Fatalf("reset = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResetAwareSelector_ManagerPicksSoonestWeeklyReset(t *testing.T) {
	ctx := context.Background()
	reg := registry.GetGlobalRegistry()
	manager := NewManager(nil, &ResetAwareSelector{}, nil)
	provider := "claude"
	model := "reset-aware-manager-model"
	manager.RegisterExecutor(&issue7756DummyExecutor{id: provider})

	now := time.Now()
	laterID := "reset-aware-manager-a-later"
	soonID := "reset-aware-manager-b-soon"
	for _, auth := range []*Auth{
		claudeAuthWithWeeklyReset(laterID, now, now.Add(5*24*time.Hour)),
		claudeAuthWithWeeklyReset(soonID, now, now.Add(20*time.Hour)),
	} {
		auth.Status = StatusActive
		reg.RegisterClient(auth.ID, provider, []*registry.ModelInfo{{ID: model}})
		id := auth.ID
		t.Cleanup(func() { reg.UnregisterClient(id) })
		if _, errReg := manager.Register(ctx, auth); errReg != nil {
			t.Fatalf("Register(%s) error = %v", auth.ID, errReg)
		}
	}
	manager.RefreshSchedulerAll()

	for i := 0; i < 3; i++ {
		selected, _, errPick := manager.pickNext(ctx, provider, model, cliproxyexecutor.Options{}, nil)
		if errPick != nil {
			t.Fatalf("pickNext() error = %v", errPick)
		}
		if selected == nil || selected.ID != soonID {
			t.Fatalf("pickNext() #%d = %v, want %s", i, selected, soonID)
		}
	}

	// With the soonest credential already tried, the request fails over to the other one.
	selected, _, errPick := manager.pickNext(ctx, provider, model, cliproxyexecutor.Options{}, map[string]struct{}{soonID: {}})
	if errPick != nil {
		t.Fatalf("pickNext(tried) error = %v", errPick)
	}
	if selected == nil || selected.ID != laterID {
		t.Fatalf("pickNext(tried) = %v, want %s", selected, laterID)
	}
}

// claudeAuthWithWindows builds a Claude credential whose last response reported both windows.
// A zero fiveHourReset leaves the 5-hour headers out.
func claudeAuthWithWindows(id string, observedAt, fiveHourReset, weeklyReset time.Time) *Auth {
	auth := claudeAuthWithWeeklyReset(id, observedAt, weeklyReset)
	if !fiveHourReset.IsZero() {
		auth.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Reset"] = strconv.FormatInt(fiveHourReset.Unix(), 10)
		auth.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Status"] = "allowed"
	}
	return auth
}

func TestResetAwareSelectorPick_RunningFiveHourWindowBeatsIdle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	observed := now.Add(-time.Minute)
	running := claudeAuthWithWindows("a-running", observed, now.Add(2*time.Hour), now.Add(5*24*time.Hour))
	// Idle: its last window ended an hour ago, even though its weekly window resets sooner.
	idle := claudeAuthWithWindows("b-idle", observed, now.Add(-time.Hour), now.Add(24*time.Hour))

	if got := pickWithResetAware(t, now, "", running, idle); got.ID != "a-running" {
		t.Fatalf("Pick() = %q, want a-running (keep the idle window in reserve)", got.ID)
	}
}

func TestResetAwareSelectorPick_SoonestEndingFiveHourWindowWins(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	observed := now.Add(-time.Minute)
	endsLater := claudeAuthWithWindows("a-later", observed, now.Add(4*time.Hour), now.Add(24*time.Hour))
	endsSoon := claudeAuthWithWindows("b-soon", observed, now.Add(30*time.Minute), now.Add(5*24*time.Hour))

	if got := pickWithResetAware(t, now, "", endsLater, endsSoon); got.ID != "b-soon" {
		t.Fatalf("Pick() = %q, want b-soon (its leftover is lost first)", got.ID)
	}
}

func TestResetAwareSelectorPick_IdleCredentialsUseSoonestWeeklyReset(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	observed := now.Add(-6 * time.Hour)
	weeklyLater := claudeAuthWithWindows("a-weekly-later", observed, now.Add(-time.Hour), now.Add(4*24*time.Hour))
	weeklySoon := claudeAuthWithWindows("b-weekly-soon", observed, now.Add(-2*time.Hour), now.Add(24*time.Hour))

	if got := pickWithResetAware(t, now, "", weeklyLater, weeklySoon); got.ID != "b-weekly-soon" {
		t.Fatalf("Pick() = %q, want b-weekly-soon", got.ID)
	}
}

func TestResetAwareSelectorPick_UnobservedDoesNotInterruptRunningWindow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	running := claudeAuthWithWindows("b-running", now.Add(-time.Minute), now.Add(3*time.Hour), now.Add(5*24*time.Hour))
	fresh := &Auth{ID: "a-fresh", Provider: "claude"}

	if got := pickWithResetAware(t, now, "", running, fresh); got.ID != "b-running" {
		t.Fatalf("Pick() = %q, want b-running (a-fresh stays in reserve)", got.ID)
	}
}

// TestResetAwareSelectorPick_HandOverKeepsWorkContinuous walks one account running out, the
// other taking over with a fresh window, and the first coming back without stealing traffic.
func TestResetAwareSelectorPick_HandOverKeepsWorkContinuous(t *testing.T) {
	t.Parallel()
	model := "claude-test"
	start := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	work := claudeAuthWithWindows("a-work", start, start.Add(5*time.Hour), start.Add(48*time.Hour))
	personal := claudeAuthWithWindows("b-personal", start.Add(-24*time.Hour), start.Add(-19*time.Hour), start.Add(96*time.Hour))

	// 09:00: work's window is running, personal is idle in reserve.
	if got := pickWithResetAware(t, start, model, work, personal); got.ID != "a-work" {
		t.Fatalf("09:00 Pick() = %q, want a-work", got.ID)
	}

	// 11:00: work hits its 5-hour limit and cools down until 14:00; personal starts a window.
	at11 := start.Add(2 * time.Hour)
	work.ModelStates = map[string]*ModelState{model: {
		Status:         StatusActive,
		Unavailable:    true,
		NextRetryAfter: start.Add(5 * time.Hour),
		Quota:          QuotaState{Exceeded: true, NextRecoverAt: start.Add(5 * time.Hour)},
	}}
	if got := pickWithResetAware(t, at11, model, work, personal); got.ID != "b-personal" {
		t.Fatalf("11:00 Pick() = %q, want b-personal", got.ID)
	}
	personal.Quota.ObservedAt = at11
	personal.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Reset"] = strconv.FormatInt(at11.Add(5*time.Hour).Unix(), 10)

	// 14:30: work has recovered with a fresh window, but personal's window is still running,
	// so traffic stays on personal and work's full window waits in reserve.
	at1430 := start.Add(5*time.Hour + 30*time.Minute)
	work.ModelStates = nil
	if got := pickWithResetAware(t, at1430, model, work, personal); got.ID != "b-personal" {
		t.Fatalf("14:30 Pick() = %q, want b-personal", got.ID)
	}
}

func TestResetAwareSelector_RemembersResetsAcrossRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 16, 22, 50, 0, 0, time.UTC)
	observed := now.Add(-10 * time.Minute)
	// Before the restart both accounts have answered: personal's window ends first.
	work := claudeAuthWithWindows("a-work", observed, now.Add(4*time.Hour), now.Add(11*time.Hour))
	personal := claudeAuthWithWindows("b-personal", observed, now.Add(2*time.Hour), now.Add(59*time.Hour))
	before := NewResetAwareSelector(dir)
	before.nowFunc = func() time.Time { return now }
	if got := before.pick([]*Auth{work, personal}, now); got == nil || got.ID != "b-personal" {
		t.Fatalf("before restart Pick() = %v, want b-personal", got)
	}
	if !strings.HasSuffix(before.statePath, ".state") {
		t.Fatalf("state file %q must not end in .json (the auth watcher would load it)", before.statePath)
	}

	// After the restart the proxy has no observations; the selector reads them back.
	after := NewResetAwareSelector(dir)
	freshWork := &Auth{ID: "a-work", Provider: "claude"}
	freshPersonal := &Auth{ID: "b-personal", Provider: "claude"}
	if got := after.pick([]*Auth{freshWork, freshPersonal}, now.Add(time.Minute)); got == nil || got.ID != "b-personal" {
		t.Fatalf("after restart Pick() = %v, want b-personal (remembered running window)", got)
	}
}

func TestResetAwareSelector_WithoutStateDirForgets(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 22, 50, 0, 0, time.UTC)
	personal := claudeAuthWithWindows("b-personal", now, now.Add(2*time.Hour), now.Add(59*time.Hour))
	NewResetAwareSelector("").pick([]*Auth{personal}, now)

	after := NewResetAwareSelector("")
	got := after.pick([]*Auth{{ID: "a-work", Provider: "claude"}, {ID: "b-personal", Provider: "claude"}}, now)
	if got == nil || got.ID != "a-work" {
		t.Fatalf("Pick() = %v, want a-work (nothing remembered, lowest ID probed)", got)
	}
}

func TestResetAwareSelector_IgnoresCorruptStateFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, resetAwareStateFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 22, 50, 0, 0, time.UTC)
	got := NewResetAwareSelector(dir).pick([]*Auth{{ID: "a-work", Provider: "claude"}}, now)
	if got == nil || got.ID != "a-work" {
		t.Fatalf("Pick() = %v, want a-work", got)
	}
}

func TestResetAwareSelector_RewritesOnlyWhenResetsChange(t *testing.T) {
	t.Parallel()
	s := NewResetAwareSelector("")
	now := time.Date(2026, 12, 16, 22, 50, 0, 0, time.UTC)
	auth := claudeAuthWithWindows("a", now, now.Add(time.Hour), now.Add(24*time.Hour))
	if !s.rememberLocked(auth.ID, now, auth.Quota.Signals) {
		t.Fatalf("first observation should count as a change")
	}
	auth.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Utilization"] = "0.9"
	if s.rememberLocked(auth.ID, now.Add(time.Minute), auth.Quota.Signals) {
		t.Fatalf("same reset times with new usage should not rewrite the file")
	}
	auth.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Reset"] = strconv.FormatInt(now.Add(6*time.Hour).Unix(), 10)
	if !s.rememberLocked(auth.ID, now.Add(5*time.Hour), auth.Quota.Signals) {
		t.Fatalf("a new 5-hour window should count as a change")
	}
}

func TestResetAwareSelector_ForgetsStaleEntries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	old := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	now := old.Add(9 * 24 * time.Hour)
	s := NewResetAwareSelector(dir)
	s.pick([]*Auth{claudeAuthWithWindows("a-old", old, old.Add(time.Hour), old.Add(24*time.Hour))}, old)
	s.pick([]*Auth{claudeAuthWithWindows("b-new", now, now.Add(time.Hour), now.Add(24*time.Hour))}, now)

	raw, err := os.ReadFile(filepath.Join(dir, resetAwareStateFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "a-old") || !strings.Contains(string(raw), "b-new") {
		t.Fatalf("state file = %s, want only b-new", raw)
	}
}

const sampleClaudeUsage = `{"five_hour":{"utilization":56.0,"resets_at":"2026-12-17T06:10:00+00:00"},` +
	`"seven_day":{"utilization":29.0,"resets_at":"2026-12-19T15:00:00+00:00"},"seven_day_opus":null,"extra_usage":{}}`

func TestClaudeUsageResets(t *testing.T) {
	t.Parallel()
	resets, err := ClaudeUsageResets([]byte(sampleClaudeUsage))
	if err != nil {
		t.Fatal(err)
	}
	if resets["anthropic-ratelimit-unified-5h-reset"] != strconv.FormatInt(time.Date(2026, 12, 17, 6, 10, 0, 0, time.UTC).Unix(), 10) ||
		resets["anthropic-ratelimit-unified-7d-reset"] != strconv.FormatInt(time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC).Unix(), 10) {
		t.Fatalf("resets = %v", resets)
	}

	idle, err := ClaudeUsageResets([]byte(`{"five_hour":{"utilization":0,"resets_at":null},"seven_day":{"resets_at":"2026-12-19T15:00:00+00:00"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, running := idle["anthropic-ratelimit-unified-5h-reset"]; running || len(windowSignals(idle, false)) != 1 {
		t.Fatalf("idle resets = %v, want only the weekly reset", idle)
	}
	if resets["anthropic-ratelimit-unified-5h-utilization"] != "0.56" || resets["anthropic-ratelimit-unified-7d-utilization"] != "0.29" {
		t.Fatalf("utilization = %v, want fractions 0.56 and 0.29", resets)
	}
	if _, err := ClaudeUsageResets([]byte("not json")); err == nil {
		t.Fatalf("want an error for a broken body")
	}
}

// TestResetAwareSelector_PolledUsageCoversUnseenCredential is the situation after a restart:
// work answered live (window ends 03:10 local), personal has not answered but its usage says
// its window ends sooner (01:10), so personal must win.
func TestResetAwareSelector_PolledUsageCoversUnseenCredential(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 4, 40, 0, 0, time.UTC)
	work := claudeAuthWithWindows("a-work", now.Add(-time.Minute), time.Date(2026, 12, 17, 8, 10, 0, 0, time.UTC), time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC))
	personal := &Auth{ID: "b-personal", Provider: "claude"}
	s := NewResetAwareSelector("")
	if got := s.pick([]*Auth{work, personal}, now); got.ID != "a-work" {
		t.Fatalf("before the usage lookup Pick() = %q, want a-work", got.ID)
	}

	resets, err := ClaudeUsageResets([]byte(sampleClaudeUsage))
	if err != nil {
		t.Fatal(err)
	}
	if !s.RecordUsage("b-personal", now, resets) {
		t.Fatalf("RecordUsage() = false, want a change")
	}
	if got := s.pick([]*Auth{work, personal}, now.Add(time.Second)); got.ID != "b-personal" {
		t.Fatalf("after the usage lookup Pick() = %q, want b-personal (its window ends first)", got.ID)
	}
}

func TestResetAwareSelector_NewestObservationWins(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 4, 40, 0, 0, time.UTC)
	other := claudeAuthWithWindows("z-other", now, now.Add(3*time.Hour), now.Add(48*time.Hour))
	// Live headers from 10 minutes ago say the window ends in 1 hour.
	a := claudeAuthWithWindows("a", now.Add(-10*time.Minute), now.Add(time.Hour), now.Add(24*time.Hour))
	s := NewResetAwareSelector("")
	s.pick([]*Auth{a, other}, now)

	// A newer usage lookup says the window is no longer running (used up elsewhere and reset).
	if !s.RecordUsage("a", now, map[string]string{"anthropic-ratelimit-unified-7d-reset": strconv.FormatInt(now.Add(24*time.Hour).Unix(), 10)}) {
		t.Fatalf("newer usage should be recorded")
	}
	if got := s.pick([]*Auth{a, other}, now.Add(time.Second)); got.ID != "z-other" {
		t.Fatalf("Pick() = %q, want z-other (a's window is over per the newer lookup)", got.ID)
	}
	// An older lookup does not overwrite newer data.
	if s.RecordUsage("a", now.Add(-time.Hour), map[string]string{"anthropic-ratelimit-unified-5h-reset": "1"}) {
		t.Fatalf("older usage must not replace newer data")
	}
}

func TestUnwrapResetAwareSelector(t *testing.T) {
	t.Parallel()
	inner := NewResetAwareSelector("")
	if UnwrapResetAwareSelector(inner) != inner {
		t.Fatalf("direct selector not unwrapped")
	}
	if UnwrapResetAwareSelector(NewSessionAffinitySelector(inner)) != inner {
		t.Fatalf("selector inside session affinity not unwrapped")
	}
	if UnwrapResetAwareSelector(&RoundRobinSelector{}) != nil {
		t.Fatalf("round-robin unwrapped to a reset-aware selector")
	}
}
