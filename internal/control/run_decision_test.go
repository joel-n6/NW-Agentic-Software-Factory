package control

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func controlDigest(s string) string { return contracts.SHA256([]byte(s)) }

func decisionFixture(t *testing.T, expires time.Time) (runControls, string) {
	t.Helper()
	dir, c := startupFixture(t)
	root, err := privateInstallRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	target := runTarget{
		Pull:         contracts.ReviewPullIdentity{Scope: c.Scope, PullID: 100, PullNumber: 10, Base: controlDigest("base"), Head: controlDigest("head")},
		Installation: controlDigest("installation"), Run: controlDigest("run"), Policy: controlDigest("policy"), Grant: controlDigest("grant"), Evidence: controlDigest("proof"), Operator: 501, Expires: expires.UTC(),
	}
	if err := initializeRunRecord(root, target); err != nil {
		t.Fatal(err)
	}
	binding, err := contracts.Digest(target)
	if err != nil {
		t.Fatal(err)
	}
	return runControls{root, target, func(context.Context, runTarget) error { return nil }}, binding
}

func TestRunControlPauseReconcileResume(t *testing.T) {
	r, b := decisionFixture(t, time.Now().Add(time.Hour))
	ctx := t.Context()
	effect := controlDigest("write")
	intent := runChange{Action: "reserve", Binding: b, Request: controlDigest("intent"), Effect: effect}
	if s, err := r.change(ctx, &intent); err != nil || s.Pending != effect {
		t.Fatal(s, err)
	}
	if _, err := r.change(ctx, &intent); err == nil {
		t.Fatal("replayed reservation")
	}
	pause := controlDigest("pause")
	first, err := r.decide(ctx, 501, 1, b, pause, "pause")
	if err != nil || first.State != "paused" || first.Pending != effect {
		t.Fatal(first, err)
	}
	root, err := privateInstallRoot(r.root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	r.root = root
	if got, err := r.change(ctx, nil); err != nil || got != first {
		t.Fatal("lost paused state after reopen", err)
	}
	if _, err := r.decide(ctx, 501, 2, b, controlDigest("premature"), "resume"); err == nil {
		t.Fatal("resumed uncertain operation")
	}
	receipt := runChange{Sequence: 2, Action: "observed", Binding: b, Request: controlDigest("observer"), Effect: controlDigest("wrong"), Receipt: controlDigest("receipt")}
	if _, err := r.change(ctx, &receipt); err == nil {
		t.Fatal("accepted foreign observation")
	}
	receipt.Effect = effect
	if got, err := r.change(ctx, &receipt); err != nil || got.Pending != "" || got.State != "paused" {
		t.Fatal(got, err)
	}
	if replay, err := r.decide(ctx, 501, 1, b, pause, "pause"); err != nil || replay != first {
		t.Fatal("changed original receipt", err)
	}
	intent.Sequence = 3
	intent.Effect = controlDigest("different")
	intent.Request = controlDigest("second")
	if _, err := r.change(ctx, &intent); err == nil {
		t.Fatal("published while paused")
	}
	for _, bad := range []struct {
		uid      uint32
		ver      int
		bind, id string
	}{
		{0, 3, b, controlDigest("root")}, {502, 3, b, controlDigest("foreign")}, {501, 2, b, controlDigest("stale")}, {501, 3, controlDigest("other"), controlDigest("scope")}, {501, 3, b, pause},
	} {
		if _, err := r.decide(ctx, bad.uid, bad.ver, bad.bind, bad.id, "resume"); err == nil {
			t.Fatal("accepted invalid response")
		}
	}
	validate := r.revalidate
	r.revalidate = nil
	if _, err := r.decide(ctx, 501, 3, b, controlDigest("resume"), "resume"); err == nil {
		t.Fatal("unchecked resume")
	}
	r.revalidate = func(context.Context, runTarget) error { return errRunHold }
	if _, err := r.decide(ctx, 501, 3, b, controlDigest("resume"), "resume"); err == nil {
		t.Fatal("revoked resume")
	}
	r.revalidate = validate
	if got, err := r.decide(ctx, 501, 3, b, controlDigest("resume"), "resume"); err != nil || got.State != "running" {
		t.Fatal(got, err)
	}
	intent.Sequence = 4
	intent.Effect = effect
	if _, err := r.change(ctx, &intent); err == nil {
		t.Fatal("replayed observed effect")
	}
	intent.Effect = controlDigest("next")
	if _, err := r.change(ctx, &intent); err != nil {
		t.Fatal(err)
	}
}

func TestRunControlTerminalAndExpired(t *testing.T) {
	for _, action := range []string{"deny", "stop"} {
		r, b := decisionFixture(t, time.Now().Add(-time.Hour))
		ctx := t.Context()
		if _, err := r.decide(ctx, 501, 0, b, controlDigest("pause"), "pause"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.decide(ctx, 501, 1, b, controlDigest("resume"), "resume"); err == nil {
			t.Fatal("expired resume")
		}
		if _, err := r.decide(ctx, 501, 1, b, controlDigest(action), action); err != nil {
			t.Fatal(err)
		}
		if _, err := r.decide(ctx, 501, 2, b, controlDigest("restart"), "resume"); err == nil {
			t.Fatal("terminal decision lost")
		}
		if err := initializeRunRecord(r.root, r.target); err == nil {
			t.Fatal("reinitialized consumed run")
		}
		r.target.Expires = time.Now().UTC().Add(time.Hour)
		if _, err := r.change(ctx, nil); err == nil {
			t.Fatal("silently extended grant")
		}
	}
}

func TestRunControlConcurrentAndDamaged(t *testing.T) {
	r, b := decisionFixture(t, time.Now().Add(time.Hour))
	ctx := t.Context()
	var wg sync.WaitGroup
	wins := make(chan runStatus, 2)
	for _, action := range []string{"pause", "stop"} {
		wg.Go(func() {
			if s, err := r.decide(ctx, 501, 0, b, controlDigest(action), action); err == nil {
				wins <- s
			}
		})
	}
	wg.Wait()
	if len(wins) != 1 {
		t.Fatal("two decisions for same version", len(wins))
	}
	if got, err := r.change(ctx, nil); err != nil || got != <-wins {
		t.Fatal("wrong persisted decision", err)
	}
	if err := os.WriteFile(filepath.Join(r.root.Name(), runFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.change(ctx, nil); err == nil {
		t.Fatal("damaged record accepted")
	}
}

func TestRunControlMergeOverlapsStop(t *testing.T) {
	r, b := decisionFixture(t, time.Now().Add(time.Hour))
	ctx := t.Context()
	effect := controlDigest("merge")
	intent := runChange{Action: "reserve", Binding: b, Request: controlDigest("merge-request"), Effect: effect}
	if _, err := r.change(ctx, &intent); err != nil {
		t.Fatal(err)
	}
	if got, err := r.decide(ctx, 501, 1, b, controlDigest("stop"), "stop"); err != nil || got.State != "stopped" || got.Pending != effect {
		t.Fatal(got, err)
	}
	observed := runChange{Action: "merged", Binding: b, Sequence: 2, Request: controlDigest("read"), Effect: effect, Receipt: controlDigest("remote-merge")}
	if got, err := r.change(ctx, &observed); err != nil || got.State != "merged" || got.Pending != "" {
		t.Fatal(got, err)
	}
	if _, err := r.decide(ctx, 501, 3, b, controlDigest("resume"), "resume"); err == nil {
		t.Fatal("reopened merged run")
	}
	intent.Sequence = 3
	intent.Request = controlDigest("new-request")
	intent.Effect = controlDigest("new-effect")
	if _, err := r.change(ctx, &intent); err == nil {
		t.Fatal("accepted effect after merge")
	}
}

func TestRunControlCancelDuringValidation(t *testing.T) {
	r, b := decisionFixture(t, time.Now().Add(time.Hour))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.revalidate = func(context.Context, runTarget) error { cancel(); return nil }
	if _, err := r.change(ctx, &runChange{Action: "reserve", Binding: b, Request: controlDigest("req"), Effect: controlDigest("effect")}); err == nil {
		t.Fatal("admitted canceled write")
	}
	if got, err := r.change(t.Context(), nil); err != nil || got.Sequence != 0 || got.Pending != "" {
		t.Fatal(got, err)
	}
}
