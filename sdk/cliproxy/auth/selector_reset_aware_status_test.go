package auth

import (
	"testing"
	"time"
)

func TestResetAwareSelectorStatus_ReportsAccountsAndNext(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	work := claudeAuthWithWindows("a-work", now.Add(-time.Minute), now.Add(2*time.Hour), now.Add(5*24*time.Hour))
	work.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Utilization"] = "0.4"
	work.Metadata = map[string]any{"email": "work@example.com", "refresh_token": "r"}
	// Personal: its 5-hour window ended; its weekly window resets in a day.
	personal := claudeAuthWithWindows("b-personal", now.Add(-6*time.Hour), now.Add(-time.Hour), now.Add(24*time.Hour))
	personal.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Utilization"] = "0.9"
	personal.Quota.Signals["Anthropic-Ratelimit-Unified-7d-Utilization"] = "0.25"

	s := NewResetAwareSelector("")
	status := s.Status([]*Auth{personal, work, {ID: "codex", Provider: "codex"}}, now)

	if status.Next != "a-work" || status.NextReason == "" {
		t.Fatalf("next = %q (%q), want a-work with a reason", status.Next, status.NextReason)
	}
	if status.LastServed != nil {
		t.Fatalf("last served = %+v before any request", status.LastServed)
	}
	if len(status.Accounts) != 2 || status.Accounts[0].ID != "a-work" || status.Accounts[1].ID != "b-personal" {
		t.Fatalf("accounts = %+v, want the two Claude accounts sorted by ID", status.Accounts)
	}
	w, p := status.Accounts[0], status.Accounts[1]
	if w.Email != "work@example.com" || w.State != "ready" {
		t.Fatalf("work = %+v", w)
	}
	if w.FiveHour.ResetsAt == nil || !w.FiveHour.ResetsAt.Equal(now.Add(2*time.Hour)) || w.FiveHour.UsedPercent == nil || *w.FiveHour.UsedPercent != 40 {
		t.Fatalf("work 5-hour window = %+v", w.FiveHour)
	}
	if p.FiveHour.ResetsAt != nil || p.FiveHour.UsedPercent == nil || *p.FiveHour.UsedPercent != 0 {
		t.Fatalf("personal 5-hour window = %+v, want ended (0%% used)", p.FiveHour)
	}
	if p.Weekly.ResetsAt == nil || p.Weekly.UsedPercent == nil || *p.Weekly.UsedPercent != 25 {
		t.Fatalf("personal weekly window = %+v", p.Weekly)
	}
}

func TestResetAwareSelectorStatus_CoolingDownIsNotNext(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	limited := claudeAuthWithWindows("a-limited", now.Add(-time.Minute), now.Add(time.Hour), now.Add(5*24*time.Hour))
	// What a 429 on the 5-hour or weekly limit leaves behind.
	limited.Quota.Exceeded = true
	limited.Quota.Reason = "credential_quota"
	limited.Quota.NextRecoverAt = now.Add(time.Hour)
	other := claudeAuthWithWindows("b-other", now.Add(-time.Minute), time.Time{}, now.Add(3*24*time.Hour))

	status := NewResetAwareSelector("").Status([]*Auth{limited, other}, now)
	if status.Next != "b-other" {
		t.Fatalf("next = %q, want b-other while a-limited cools down", status.Next)
	}
	if a := status.Accounts[0]; a.State != "cooling down" || a.Until == nil || !a.Until.Equal(now.Add(time.Hour)) {
		t.Fatalf("a-limited = %+v, want cooling down until %s", a, now.Add(time.Hour))
	}
}

func TestResetAwareSelectorOnResult_TracksLastServedClaudeRequest(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	s := NewResetAwareSelector("")
	s.nowFunc = func() time.Time { return now }

	s.OnResult(Result{AuthID: "a", Provider: "claude", Model: "claude-opus-5-5", Success: true})
	s.OnResult(Result{AuthID: "b", Provider: "claude", Success: false})
	s.OnResult(Result{AuthID: "c", Provider: "codex", Success: true})

	got := s.Status(nil, now).LastServed
	if got == nil || got.ID != "a" || got.Model != "claude-opus-5-5" || !got.At.Equal(now) {
		t.Fatalf("last served = %+v, want a (failures and other providers ignored)", got)
	}
}

func TestManagerUpdateSessionAffinity_ReachesWrappedResetAwareSelector(t *testing.T) {
	t.Parallel()
	inner := NewResetAwareSelector("")
	manager := NewManager(nil, NewSessionAffinitySelector(inner), nil)
	manager.updateSessionAffinity(Result{AuthID: "a", Provider: "claude", Success: true})
	if got := inner.Status(nil, time.Now()).LastServed; got == nil || got.ID != "a" {
		t.Fatalf("last served = %+v, want a", got)
	}
}
