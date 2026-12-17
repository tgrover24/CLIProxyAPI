package cliproxy

import (
	"path/filepath"
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestResetAwareRoutingSelector(t *testing.T) {
	for _, input := range []string{"reset-aware", "Reset-Aware", "resetaware", "soonest-reset"} {
		state := normalizedRoutingRuntimeState(&internalconfig.Config{
			Routing: internalconfig.RoutingConfig{Strategy: input},
		})
		if state.strategy != "reset-aware" {
			t.Fatalf("strategy(%q) = %q, want reset-aware", input, state.strategy)
		}
		if _, ok := newRoutingSelector(state).(*coreauth.ResetAwareSelector); !ok {
			t.Fatalf("selector type = %T, want *auth.ResetAwareSelector", newRoutingSelector(state))
		}
	}
}

func TestResetAwareRoutingSelectorWithSessionAffinity(t *testing.T) {
	state := normalizedRoutingRuntimeState(&internalconfig.Config{
		Routing: internalconfig.RoutingConfig{Strategy: "reset-aware", SessionAffinity: true},
	})
	if _, ok := newRoutingSelector(state).(*coreauth.SessionAffinitySelector); !ok {
		t.Fatalf("selector type = %T, want *auth.SessionAffinitySelector wrapping reset-aware", newRoutingSelector(state))
	}
}

func TestResetAwareRoutingSelectorKeepsStateInAuthDir(t *testing.T) {
	dir := t.TempDir()
	state := normalizedRoutingRuntimeState(&internalconfig.Config{
		AuthDir: dir,
		Routing: internalconfig.RoutingConfig{Strategy: "reset-aware"},
	})
	if state.resetStateDir != filepath.Clean(dir) {
		t.Fatalf("resetStateDir = %q, want %q", state.resetStateDir, dir)
	}
	other := normalizedRoutingRuntimeState(&internalconfig.Config{
		AuthDir: filepath.Join(dir, "other"),
		Routing: internalconfig.RoutingConfig{Strategy: "reset-aware"},
	})
	if state.equal(other) {
		t.Fatalf("a different auth dir must rebuild the selector")
	}
}
