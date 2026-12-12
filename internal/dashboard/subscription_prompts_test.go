//go:build darwin || linux

package dashboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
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
	t.Setenv("CODEX_HOME", filepath.Join(bin, "codex-home"))
	prompts := newSubscriptionPrompts(t.Context())
	t.Cleanup(prompts.close)
	reservation, err := subscription.Reserve(subscription.Codex)
	if err != nil {
		t.Fatal(err)
	}
	result, err := prompts.start(t.Context(), reservation, subscription.SignedOut)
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
	// The shutdown released the profile, and a closed console starts nothing
	// and gives the new reservation back.
	reservation, err = subscription.Reserve(subscription.Codex)
	if err != nil {
		t.Fatalf("profile still reserved after shutdown: %v", err)
	}
	if _, err := prompts.start(t.Context(), reservation, subscription.SignedOut); err == nil {
		t.Fatal("closed console started another prompt")
	}
	if again, err := subscription.Reserve(subscription.Codex); err != nil {
		t.Fatalf("closed console kept the reservation: %v", err)
	} else {
		again.Release()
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
	started := filepath.Join(bin, "started")
	script := "#!/bin/sh\necho $$ > " + started + ".tmp && /bin/mv " + started + ".tmp " + started +
		"\nwhile :; do /bin/sleep 0.01; done\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CODEX_HOME", filepath.Join(bin, "codex-home"))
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
	data, err := os.ReadFile(started)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(string(data), &pid); err != nil || pid <= 1 {
		t.Fatalf("status harness pid %q: %v", data, err)
	}
	prompts.close()
	// Shutdown returns only after the status harness has been stopped and
	// reaped. The readback's result reaches this test just afterwards.
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("status harness %d still exists after the console closed: %v", pid, err)
	}
	select {
	case got := <-done:
		if got != subscription.Unconfirmed {
			t.Fatalf("interrupted status check reported %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("status check did not return after the console closed")
	}
	if got := prompts.status(t.Context(), subscription.Codex); got != subscription.Unconfirmed {
		t.Fatalf("status check ran after the console closed: %q", got)
	}
}

// A refresh that follows a finished sign-in must not show a readback that
// started before the sign-in ended, which may describe the credential it
// replaced. Requests in between still share one readback.
func TestRefreshAfterASignInEndsReadsTheHarnessAgain(t *testing.T) {
	prompts := newSubscriptionPrompts(t.Context())
	t.Cleanup(prompts.close)
	started, release := make(chan int, 8), make(chan struct{})
	reads := 0
	probe := &subscriptionProbe{prompts: prompts, read: func(context.Context) []subscription.Account {
		reads++
		read := reads
		started <- read
		if read == 1 {
			<-release
			return []subscription.Account{{ID: subscription.Codex, Status: subscription.OtherCredential}}
		}
		return []subscription.Account{{ID: subscription.Codex, Status: subscription.SignedIn}}
	}}
	early := make(chan []subscription.Account, 1)
	go func() { early <- probe.accounts(t.Context()) }()
	if read := <-started; read != 1 {
		t.Fatalf("first readback was %d", read)
	}
	// The sign-in ends while the first readback is still running.
	prompts.mu.Lock()
	prompts.ended++
	prompts.mu.Unlock()
	late := make(chan []subscription.Account, 1)
	go func() { late <- probe.accounts(t.Context()) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if accounts := <-early; len(accounts) != 1 || accounts[0].Status != subscription.OtherCredential {
		t.Fatalf("earlier request: %v", accounts)
	}
	if accounts := <-late; len(accounts) != 1 || accounts[0].Status != subscription.SignedIn {
		t.Fatalf("refresh after the sign-in ended reused the earlier readback: %v", accounts)
	}
	if read := <-started; read != 2 || len(started) != 0 {
		t.Fatalf("expected exactly one fresh readback, got read %d and %d more", read, len(started))
	}
}
