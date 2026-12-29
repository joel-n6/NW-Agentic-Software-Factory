package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestUnattendedStopsAtEveryFailedStage(t *testing.T) {
	hash := func(s string) string { return contracts.SHA256([]byte(s)) }
	id := contracts.ReviewPullIdentity{Scope: contracts.Scope{ProjectID: "demo", RepositoryID: "repo", SourceID: "native"}, PullNumber: 4, PullID: 55, Base: hash("base"), Head: hash("head")}
	for _, stop := range []string{"open", "opened", "observe", "ready", "missing", "review-ready", "decide", "unsigned", "decision", "code", "security", "policy", "gate", "verified", "revoked", "success"} {
		t.Run(stop, func(t *testing.T) {
			var calls []string
			merged := false
			held := errors.New("held")
			step := func(name string) error {
				calls = append(calls, name)
				if stop == name {
					return held
				}
				return nil
			}
			s := trialStages{
				guard: func(context.Context) error {
					if stop == "revoked" && len(calls) > 0 && calls[len(calls)-1] == "verified" {
						return held
					}
					return nil
				},
				open: func(context.Context) (contracts.ReviewPullIdentity, error) { return id, step("open") },
				observe: func(_ context.Context, got contracts.ReviewPullIdentity) error {
					if got != id {
						t.Fatal("changed pull")
					}
					return step("observe")
				},
				ready: func(context.Context) (string, error) {
					if stop == "missing" {
						return "", nil
					}
					return hash("proof"), step("ready")
				},
				decide: func(_ context.Context, proof string) (string, error) {
					if proof != hash("proof") {
						t.Fatal("wrong proof")
					}
					if stop == "unsigned" {
						return "", nil
					}
					return hash("decision"), step("decide")
				},
				publish: func(_ context.Context, role string) error { return step(role) },
				gate: func(_ context.Context, digest string) error {
					if digest != hash("decision") {
						t.Fatal("wrong statement")
					}
					return step("gate")
				},
				merge: func(_ context.Context, digest string) (string, error) {
					merged = true
					if digest != hash("decision") {
						t.Fatal("wrong merge")
					}
					return hash("merge"), step("merge")
				},
				record: func(name string, v any) error {
					if name == "review-ready" {
						marker := v.(trialReviewTiming)
						if marker.Evidence != hash("proof") || marker.At.IsZero() {
							t.Fatal("invalid review timing")
						}
					}
					if name == "code" || name == "policy" || name == "security" {
						return step(name + "-saved")
					}
					return step(name)
				},
			}
			err := s.run(t.Context())
			if (err == nil) != (stop == "success") || merged != (stop == "success") {
				t.Fatal(calls, err)
			}
			if merged && strings.Join(calls, " ") != "open opened observe ready review-ready decide decision code code-saved security security-saved policy policy-saved gate verified merge merged" {
				t.Fatal(calls)
			}
			if errors.Is(err, held) && stop != "revoked" && calls[len(calls)-1] != stop {
				t.Fatal(calls)
			}
		})
	}
}

func TestTrialDispatchTiming(t *testing.T) {
	var out bytes.Buffer
	j := trialJournal{dir: t.TempDir(), output: &out}
	proof := contracts.SHA256([]byte("review"))
	revoked := errors.New("revoked")
	calls := 0
	guard := func(context.Context) error { calls++; return revoked }
	if j.beforeCheck(t.Context(), "other", proof, guard) == nil || j.beforeCheck(t.Context(), "code", "", guard) == nil || out.Len() != 0 || calls != 0 {
		t.Fatal("accepted invalid dispatch")
	}
	for _, role := range []string{"code", "security", "policy"} {
		out.Reset()
		if err := j.beforeCheck(t.Context(), role, proof, guard); !errors.Is(err, revoked) {
			t.Fatal("ignored revocation", err)
		}
		key := "dispatch-" + role
		b, err := os.ReadFile(j.path(key))
		if err != nil {
			t.Fatal(err)
		}
		var marker trialReviewTiming
		if json.Unmarshal(b, &marker) != nil || marker.Evidence != proof || marker.At.IsZero() || marker.At.Location() != time.UTC {
			t.Fatal("wrong private timing")
		}
		var event map[string]any
		if json.Unmarshal(out.Bytes(), &event) != nil || len(event) != 3 || event["stage"] != key || event["at"] == nil || event["issue"] == nil || strings.Contains(out.String(), proof) {
			t.Fatal("unexpected public event")
		}
		if err := j.beforeCheck(t.Context(), role, proof, guard); !errors.Is(err, os.ErrExist) {
			t.Fatal("reused dispatch", err)
		}
	}
	if calls != 3 {
		t.Fatal("guard ran after failed recording")
	}
}
