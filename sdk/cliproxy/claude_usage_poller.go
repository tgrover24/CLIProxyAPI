package cliproxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	defaultClaudeUsageURL   = "https://api.anthropic.com/api/oauth/usage"
	claudeUsagePollInterval = 5 * time.Minute
	// The usage lookup is a management-style read, not an upstream model call, so it gets a
	// bounded timeout like the management APICall tool.
	claudeUsageTimeout = 15 * time.Second
)

// claudeUsageURL is a variable so tests can point it at a local server.
var claudeUsageURL = defaultClaudeUsageURL

// startClaudeUsagePoller keeps the reset-aware selector informed about every Claude
// credential, including ones that have not served a request through the proxy since it
// started and usage made outside the proxy. It reads Anthropic's OAuth usage endpoint, which
// reports the 5-hour and weekly windows without spending any allowance. It does nothing
// while another routing strategy is active.
func (s *Service) startClaudeUsagePoller(ctx context.Context) {
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}, Timeout: claudeUsageTimeout}
	go func() {
		ticker := time.NewTicker(claudeUsagePollInterval)
		defer ticker.Stop()
		for {
			s.pollClaudeUsage(ctx, client)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) pollClaudeUsage(ctx context.Context, client *http.Client) {
	if s == nil || s.coreManager == nil {
		return
	}
	selector := coreauth.UnwrapResetAwareSelector(s.coreManager.Selector())
	if selector == nil {
		return
	}
	for _, auth := range s.coreManager.List() {
		if auth == nil || auth.Disabled || auth.Status == coreauth.StatusDisabled || !strings.EqualFold(auth.Provider, "claude") {
			continue
		}
		token := claudeAccessToken(auth)
		if token == "" {
			continue
		}
		body, errFetch := fetchClaudeUsage(ctx, client, token)
		if errFetch != nil {
			if ctx.Err() == nil {
				log.Debugf("reset-aware: usage lookup for %s failed: %v", auth.ID, errFetch)
			}
			continue
		}
		resets, errParse := coreauth.ClaudeUsageResets(body)
		if errParse != nil {
			log.Debugf("reset-aware: usage of %s: %v", auth.ID, errParse)
			continue
		}
		if selector.RecordUsage(auth.ID, time.Now(), resets) {
			log.Infof("reset-aware: updated reset times of %s from its usage", auth.ID)
		}
	}
}

func claudeAccessToken(auth *coreauth.Auth) string {
	if auth == nil || auth.Metadata == nil {
		return ""
	}
	token, _ := auth.Metadata["access_token"].(string)
	return strings.TrimSpace(token)
}

func fetchClaudeUsage(ctx context.Context, client *http.Client, token string) ([]byte, error) {
	req, errReq := http.NewRequestWithContext(ctx, http.MethodGet, claudeUsageURL, nil)
	if errReq != nil {
		return nil, errReq
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-cli/2.1.280 (external, cli)")
	resp, errDo := client.Do(req)
	if errDo != nil {
		return nil, errDo
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Debugf("reset-aware: closing usage response: %v", errClose)
		}
	}()
	body, errRead := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if errRead != nil {
		return nil, errRead
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return body, nil
}
