//go:build darwin || linux

package dashboard

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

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

func TestConcurrentStatusRequestsShareOneHarnessProbe(t *testing.T) {
	started, release := make(chan struct{}, 8), make(chan struct{})
	probe := &subscriptionProbe{prompts: newSubscriptionPrompts(t.Context()), read: func(context.Context) []subscription.Account {
		started <- struct{}{}
		<-release
		return []subscription.Account{{ID: subscription.Claude, Status: subscription.SignedIn}}
	}}
	results := make(chan []subscription.Account, 4)
	for range 4 {
		go func() { results <- probe.accounts(t.Context()) }()
	}
	<-started
	// A request that ends early neither waits nor cancels the shared probe.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if accounts := probe.accounts(gone); accounts != nil {
		t.Fatalf("ended request received %v", accounts)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	for range 4 {
		if accounts := <-results; len(accounts) != 1 || accounts[0].Status != subscription.SignedIn {
			t.Fatalf("shared readback: %v", accounts)
		}
	}
	if len(started) != 0 {
		t.Fatalf("%d extra harness probes started", len(started))
	}
	// A later request starts a fresh probe instead of reusing a stale result.
	if accounts := probe.accounts(t.Context()); len(accounts) != 1 || len(started) != 1 {
		t.Fatalf("later request did not probe again: %v", accounts)
	}
}

func TestClosingConsoleWaitsForAStatusProbeAndStartsNoMore(t *testing.T) {
	prompts := newSubscriptionPrompts(t.Context())
	started, stopped := make(chan struct{}), make(chan struct{})
	probe := &subscriptionProbe{prompts: prompts, read: func(ctx context.Context) []subscription.Account {
		close(started)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		close(stopped)
		return []subscription.Account{}
	}}
	go probe.accounts(t.Context())
	<-started
	prompts.close()
	select {
	case <-stopped:
	default:
		t.Fatal("console closed before its status probe stopped")
	}
	probe.read = func(context.Context) []subscription.Account {
		t.Error("status probe started after the console closed")
		return nil
	}
	if accounts := probe.accounts(t.Context()); accounts != nil {
		t.Fatalf("closed console returned %v", accounts)
	}
}

func TestClosingConsoleWaitsForASignInStatusCheck(t *testing.T) {
	bin := t.TempDir()
	started, finished := filepath.Join(bin, "started"), filepath.Join(bin, "finished")
	script := "#!/bin/sh\ntrap '/bin/sleep 0.2; echo done > " + finished + "; exit 0' TERM\necho > " + started +
		"\nwhile :; do /bin/sleep 0.01; done\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	prompts := newSubscriptionPrompts(t.Context())
	done := make(chan string, 1)
	go func() { done <- prompts.status(t.Context(), subscription.Codex) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("status check did not start")
		}
	}
	prompts.close()
	select {
	case <-done:
	default:
		t.Fatal("console closed before its sign-in status check returned")
	}
	if got := prompts.status(t.Context(), subscription.Codex); got != subscription.Unconfirmed {
		t.Fatalf("status check ran after the console closed: %q", got)
	}
}
