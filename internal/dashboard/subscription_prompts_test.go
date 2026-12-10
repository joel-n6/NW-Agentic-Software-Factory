//go:build darwin || linux

package dashboard

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/subscription"
)

func TestClosingConsoleWaitsForCanceledSubscriptionPrompt(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	prompts := newSubscriptionPrompts(t.Context())
	t.Cleanup(prompts.close)
	result, err := prompts.start(subscription.Codex)
	if err != nil {
		t.Fatal(err)
	}
	prompts.close()
	select {
	case state := <-result:
		if state != "expired" {
			t.Fatalf("console shutdown reported %q", state)
		}
	default:
		t.Fatal("console shutdown did not wait for the prompt")
	}
	if _, err := prompts.start(subscription.Codex); err == nil {
		t.Fatal("closed console started another prompt")
	}
}
