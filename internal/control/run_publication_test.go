package control

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestControlledTrialPublication(t *testing.T) {
	for _, scenario := range []string{"pass", "resume-read", "resume-merge", "pause", "stop", "deny", "lost", "missing", "lost-security", "lost-policy", "missing-security", "missing-policy", "changed", "regate", "failed-gate", "merged-in-flight"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r, b := decisionFixture(t, time.Now().Add(time.Hour))
			var writes []string
			act := func(action string) {
				status, err := r.change(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := r.decide(ctx, r.target.Operator, status.Sequence, b, controlDigest(action), action); err != nil {
					t.Fatal(err)
				}
			}
			gates := 0
			s := trialStages{
				guard:   func(context.Context) error { return nil },
				open:    func(context.Context) (contracts.ReviewPullIdentity, error) { return r.target.Pull, nil },
				observe: func(context.Context, contracts.ReviewPullIdentity) error { return nil },
				ready:   func(context.Context) (string, error) { return r.target.Evidence, nil },
				decide:  func(context.Context, string) (string, error) { return r.target.Run, nil },
				record: func(key string, _ any) error {
					if key == "verified" && scenario == "regate" {
						act("pause")
						act("resume")
					}
					return nil
				},
				publish: func(_ context.Context, role string) error {
					writes = append(writes, role)
					if scenario == "lost-"+role {
						return errors.New("response lost")
					}
					if scenario == "missing-"+role {
						return nil
					}
					if role == "code" {
						switch scenario {
						case "lost":
							return errors.New("response lost")
						case "stop", "deny":
							act(scenario)
						case "missing":
							return nil
						}
					}
					return r.root.WriteFile(role+"-receipt.json", []byte("{}"), 0600)
				},
				gate: func(context.Context, string) error {
					gates++
					if scenario == "failed-gate" || scenario == "regate" && gates == 2 {
						return errRunHold
					}
					return nil
				},
				merge: func(context.Context, string) (string, error) {
					writes = append(writes, "merge")
					if scenario == "merged-in-flight" {
						act("stop")
					}
					return controlDigest("merged"), nil
				},
			}
			reads := 0
			s.controlPublication(&r, func(context.Context) error {
				reads++
				if scenario == "resume-read" && reads == 1 || scenario == "resume-merge" && reads == 4 {
					act("pause")
					act("resume")
				}
				if scenario == "pause" {
					act("pause")
					cancel()
				}
				if scenario == "changed" {
					return errRunHold
				}
				return nil
			})
			err := s.run(ctx)
			state, e := r.change(t.Context(), nil)
			if e != nil {
				t.Fatal(e)
			}
			want := []string{"code", "security", "policy", "merge"}
			switch scenario {
			case "resume-read", "resume-merge":
				if err != nil || reads != 5 || state.State != "merged" || state.Pending != "" || (scenario == "resume-merge" && gates != 2) {
					t.Fatal(err, reads, gates, state)
				}
			case "pass", "merged-in-flight":
				if err != nil || state.State != "merged" || state.Pending != "" || gates != 1 {
					t.Fatal(err, state, gates)
				}
			case "regate", "failed-gate":
				want = want[:3]
				if err == nil || scenario == "regate" && gates != 2 {
					t.Fatal(err, gates)
				}
			case "pause", "changed":
				want = nil
				if err == nil || state.Pending != "" {
					t.Fatal(err, state)
				}
			case "stop", "deny":
				want = want[:1]
				if err == nil || state.Pending != "" {
					t.Fatal(err, state)
				}
			case "lost", "missing", "lost-security", "lost-policy", "missing-security", "missing-policy":
				role := "code"
				switch scenario {
				case "lost-security", "missing-security":
					role = "security"
				case "lost-policy", "missing-policy":
					role = "policy"
				}
				want = want[:slices.Index(want, role)+1]
				if err == nil || state.Pending == "" || s.publish(ctx, role) == nil {
					t.Fatal(err, state)
				}
			}
			if !slices.Equal(writes, want) {
				t.Fatal(writes, err)
			}
		})
	}
}

func TestPausedTrialNeverAutoResumes(t *testing.T) {
	r, b := decisionFixture(t, time.Now().Add(time.Hour))
	if _, err := r.decide(t.Context(), 501, 0, b, controlDigest("pause"), "pause"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if _, err := r.awaitRunning(ctx); err == nil || ctx.Err() == nil {
		t.Fatal(err)
	}
	if s, err := r.change(t.Context(), nil); err != nil || s.State != "paused" {
		t.Fatal(s, err)
	}
}
