package cliproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestFetchClaudeUsageSendsTokenAndOAuthBeta(t *testing.T) {
	var gotAuth, gotBeta string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotBeta = r.Header.Get("Authorization"), r.Header.Get("anthropic-beta")
		_, _ = w.Write([]byte(`{"five_hour":{"resets_at":"2026-12-17T06:10:00+00:00"},"seven_day":{"resets_at":"2026-12-19T15:00:00+00:00"}}`))
	}))
	defer server.Close()
	previous := claudeUsageURL
	claudeUsageURL = server.URL
	defer func() { claudeUsageURL = previous }()

	body, err := fetchClaudeUsage(context.Background(), server.Client(), "tok-123")
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer tok-123" || gotBeta != "oauth-2025-04-20" {
		t.Fatalf("headers Authorization=%q anthropic-beta=%q", gotAuth, gotBeta)
	}
	resets, err := coreauth.ClaudeUsageResets(body)
	if err != nil || len(resets) != 2 {
		t.Fatalf("resets = %v, err = %v", resets, err)
	}
}

func TestFetchClaudeUsageRejectsErrorStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	previous := claudeUsageURL
	claudeUsageURL = server.URL
	defer func() { claudeUsageURL = previous }()

	if _, err := fetchClaudeUsage(context.Background(), server.Client(), "tok"); err == nil {
		t.Fatalf("want an error for status 401")
	}
}

func TestClaudeAccessToken(t *testing.T) {
	if got := claudeAccessToken(&coreauth.Auth{Metadata: map[string]any{"access_token": " abc "}}); got != "abc" {
		t.Fatalf("token = %q", got)
	}
	if got := claudeAccessToken(&coreauth.Auth{}); got != "" {
		t.Fatalf("token = %q, want empty", got)
	}
}
