package github

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestTrialWriteRechecksAfterPreflight(t *testing.T) {
	revoked := errors.New("revision changed")
	current := true
	pub := TrialPublisher{Guard: func(context.Context) error {
		if !current {
			return revoked
		}
		return nil
	}}
	calls := 0
	write := func() error { calls++; return nil }
	expires := time.Now().Add(time.Minute)
	if err := pub.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	current = false
	if err := pub.guardedWrite(t.Context(), expires, write); !errors.Is(err, revoked) {
		t.Fatalf("revoked: %v", err)
	}
	current = true
	if err := pub.guardedWrite(t.Context(), time.Time{}, write); err == nil {
		t.Fatal("expired publisher")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pub.guardedWrite(ctx, expires, write); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if err := (TrialPublisher{}).guardedWrite(t.Context(), expires, write); err == nil {
		t.Fatal("missing guard")
	}
	if calls != 0 {
		t.Fatal("unexpected write")
	}
	if err := pub.guardedWrite(t.Context(), expires, write); err != nil || calls != 1 {
		t.Fatalf("current: %v calls=%d", err, calls)
	}
}

func TestTrialWriteIntentBeforeDispatch(t *testing.T) {
	target := DelegatedTarget{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "docs", ID: 5}, Issue: 9,
		Branch: TrialBase, Criteria: contracts.SHA256([]byte("approved issue")), Pull: contracts.ReviewPullIdentity{Base: baseSHA}}
	pub := TrialPublisher{Target: target, Installation: AppInstallationTarget{AppID: 12}, Guard: func(context.Context) error { return nil }}
	expires := time.Now().Add(time.Minute)
	lost := errors.New("response lost")
	reserved := map[string]TrialWriteIntent{}
	pub.Reserve = func(intent TrialWriteIntent) error {
		if _, found := reserved[intent.Operation]; found {
			return os.ErrExist
		}
		reserved[intent.Operation] = intent
		return nil
	}
	for _, tc := range []struct {
		op, path, comment, head string
		number                  uint64
	}{
		{"branch", "/git/refs", "", "", 0},
		{"commit", "/contents/" + TrialFile, "", "", 0},
		{"pull", "/pulls", "", headSHA, 0},
		{"request-code", "/issues/10/comments", codeRequest, headSHA, 10},
		{"request-security", "/issues/10/comments", securityRequest, headSHA, 10},
		{"merge", "/pulls/10/merge", "", headSHA, 10},
	} {
		t.Run(tc.op, func(t *testing.T) {
			pub.Target.Pull.Head = tc.head
			pub.Target.Pull.PullNumber = tc.number
			raw := []byte("private fixture body " + tc.op)
			calls := 0
			send := func() error {
				calls++
				got := reserved[tc.op]
				if got.Operation != tc.op || got.Repository != target.Repository || got.Issue != 9 || got.Criteria != target.Criteria || got.Publisher != 12 ||
					got.Branch != "joel/unattended-69-candidate-9" || got.Base != baseSHA || got.Head != tc.head || got.PullNumber != tc.number || got.RequestSHA256 != contracts.SHA256(raw) {
					t.Fatalf("missing exact intent before send: %+v", got)
				}
				return lost
			}
			if err := pub.writeOnce(t.Context(), expires, tc.path, tc.comment, raw, send); !errors.Is(err, lost) {
				t.Fatal(err)
			}
			if err := pub.writeOnce(t.Context(), expires, tc.path, tc.comment, raw, send); !errors.Is(err, os.ErrExist) || calls != 1 {
				t.Fatalf("duplicate dispatch: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestTrialWriteIntentGuardAfterRecord(t *testing.T) {
	pub := TrialPublisher{Guard: func(context.Context) error { return nil }}
	send := func() error { t.Fatal("unexpected dispatch"); return nil }
	expires := time.Now().Add(time.Minute)
	if err := pub.writeOnce(t.Context(), expires, "/git/refs", "", nil, send); err == nil {
		t.Fatal("missing journal")
	}
	revoked := errors.New("policy changed during sync")
	current := true
	pub.Guard = func(context.Context) error {
		if !current {
			return revoked
		}
		return nil
	}
	pub.Reserve = func(TrialWriteIntent) error { current = false; return nil }
	if err := pub.writeOnce(t.Context(), expires, "/git/refs", "", nil, send); !errors.Is(err, revoked) {
		t.Fatal(err)
	}
}
