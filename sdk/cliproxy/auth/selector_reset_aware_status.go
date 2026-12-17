package auth

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ResetAwareStatus is how the reset-aware selector sees the Claude accounts right now: who
// served the last request, who would get the next one and why, and each account's windows.
type ResetAwareStatus struct {
	LastServed *ResetAwareServed   `json:"last_served,omitempty"`
	Next       string              `json:"next,omitempty"`
	NextReason string              `json:"next_reason,omitempty"`
	Accounts   []ResetAwareAccount `json:"accounts"`
}

// ResetAwareServed names the Claude credential that answered the last successful request.
type ResetAwareServed struct {
	ID    string    `json:"id"`
	Model string    `json:"model,omitempty"`
	At    time.Time `json:"at"`
}

// ResetAwareAccount describes one Claude credential.
type ResetAwareAccount struct {
	ID    string `json:"id"`
	Email string `json:"email,omitempty"`
	// State is "ready", "cooling down" (at a limit until Until), "disabled" or "unavailable".
	State      string           `json:"state"`
	Until      *time.Time       `json:"until,omitempty"`
	ObservedAt *time.Time       `json:"observed_at,omitempty"`
	FiveHour   ResetAwareWindow `json:"five_hour"`
	Weekly     ResetAwareWindow `json:"weekly"`
}

// ResetAwareWindow is one usage window. ResetsAt is empty while a 5-hour window is not
// running; UsedPercent is empty when no observation reported it.
type ResetAwareWindow struct {
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
	UsedPercent *float64   `json:"used_percent,omitempty"`
}

// Status reports the selector's view of the Claude credentials among auths, ranking them
// exactly as Pick would for a request that any of them can serve.
func (s *ResetAwareSelector) Status(auths []*Auth, now time.Time) ResetAwareStatus {
	var claude []*Auth
	for _, auth := range auths {
		if auth != nil && executorKeyFromAuth(auth) == "claude" {
			claude = append(claude, auth)
		}
	}
	sort.Slice(claude, func(i, j int) bool { return claude[i].ID < claude[j].ID })
	available, _ := getSelectorAvailableAuths(context.Background(), claude, "claude", "", now)
	eligible := make(map[string]bool, len(available))
	for _, auth := range available {
		eligible[auth.ID] = true
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	status := ResetAwareStatus{Accounts: make([]ResetAwareAccount, 0, len(claude))}
	if s.lastServed != nil {
		served := *s.lastServed
		status.LastServed = &served
	}
	var best *resetAwareRank
	changed := false
	for _, auth := range claude {
		observedAt, signals, observedChange := s.observeLocked(auth)
		changed = changed || observedChange
		rank := newResetAwareRank(auth, observedAt, signals, now)
		if eligible[auth.ID] && (best == nil || rank.before(*best)) {
			best = &rank
		}
		status.Accounts = append(status.Accounts, describeResetAwareAccount(auth, rank, observedAt, signals, eligible[auth.ID], now))
	}
	if changed {
		s.saveLocked(now)
	}
	if best != nil {
		status.Next = best.auth.ID
		status.NextReason = best.reason()
	}
	return status
}

func describeResetAwareAccount(auth *Auth, rank resetAwareRank, observedAt time.Time, signals map[string]string, eligible bool, now time.Time) ResetAwareAccount {
	account := ResetAwareAccount{ID: auth.ID, State: "ready"}
	if _, email := auth.AccountInfo(); strings.Contains(email, "@") {
		account.Email = email
	}
	if !eligible {
		_, reason, next := isAuthBlockedForModelWithOptions(nil, auth, "", now, true)
		switch {
		case reason == blockReasonDisabled:
			account.State = "disabled"
		case next.After(now):
			// At a usage limit (or told to retry later) until next.
			account.State = "cooling down"
			account.Until = &next
		default:
			account.State = "unavailable"
		}
	}
	if !rank.observed {
		return account
	}
	account.ObservedAt = &observedAt
	if rank.running {
		reset := rank.fiveHourReset
		account.FiveHour.ResetsAt = &reset
		account.FiveHour.UsedPercent = windowUtilization(signals, "5h")
	} else {
		// The window ended since it was observed, so nothing of a new one is used yet.
		account.FiveHour.UsedPercent = new(float64)
	}
	if rank.weeklyKnown {
		reset := rank.weeklyReset
		account.Weekly.ResetsAt = &reset
		if raw, ok := claudeWindowResetAt(signals, "7d"); ok && !raw.After(now) {
			account.Weekly.UsedPercent = new(float64)
		} else {
			account.Weekly.UsedPercent = windowUtilization(signals, "7d")
		}
	}
	return account
}

// windowUtilization reads a window's utilization header (a fraction) as a percentage.
func windowUtilization(signals map[string]string, window string) *float64 {
	want := "anthropic-ratelimit-unified-" + window + "-utilization"
	for key, value := range signals {
		if !strings.EqualFold(strings.TrimSpace(key), want) {
			continue
		}
		fraction, errParse := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if errParse != nil || fraction < 0 {
			return nil
		}
		percent := fraction * 100
		return &percent
	}
	return nil
}
