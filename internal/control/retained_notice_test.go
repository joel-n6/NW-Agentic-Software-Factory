package control

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestRetainedTrialNotice(t *testing.T) {
	for _, mode := range []string{"before-open", "failed-ci", "paused", "stopped", "denied", "pending", "merged", "lost-merge", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			dir, c := startupFixture(t)
			saved, err := providerconfig.Save(ctx, dir, "", providerconfig.Empty())
			if err != nil {
				t.Fatal(err)
			}
			c.Revision = saved.Revision
			b := operator.NoticeBinding{Installation: controlDigest("installed"), Scope: c.Scope, Revision: c.Revision, OperatorUID: 501, ServiceUID: 502}
			old := func(id string) (operator.NoticeView, error) { return lookupStartupNotice(ctx, dir, b, id) }
			if err := recordStartupHold(dir, c, io.Discard, errors.New("private")); err != nil {
				t.Fatal(err)
			}
			previous, err := old("")
			if err != nil {
				t.Fatal(err)
			}
			j, err := startTrialJournal(filepath.Join(dir, "trial-50-7"), github.TrialWriteScope{Issue: 7}, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			sample, _ := decisionFixture(t, time.Now().Add(time.Hour))
			target := sample.target
			target.Installation = b.Installation
			a := trialAdmission{Issue: 7, Base: target.Pull.Base, At: time.Now().UTC(), Revision: b.Revision}
			if err := j.record("admitted", a); err != nil {
				t.Fatal(err)
			}
			lease, err := indexTrial(dir, b, 50, a)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			if _, err := old(""); !errors.Is(err, operator.ErrNoStartupNotice) {
				t.Fatal("live trial reported as interrupted", err)
			}
			if _, err := old(previous.ID); err == nil {
				t.Fatal("stale acknowledgment")
			}
			want := "trial_interrupted"
			if mode != "before-open" {
				if err := j.record("opened", target.Pull); err != nil {
					t.Fatal(err)
				}
				if mode == "failed-ci" {
					want = "trial_ci_hold"
					hold := trialFailedChecks{Pull: target.Pull, Observation: contracts.TrialCIHold{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "demo", ID: 50}, Checks: [4]string{"1", "2"}, Outcomes: [4]string{"skipped", "failed"}}}
					if err := j.record("ci-hold", hold); err != nil {
						t.Fatal(err)
					}
				} else {
					root, err := privateInstallRoot(j.dir)
					if err != nil {
						t.Fatal(err)
					}
					defer root.Close()
					if err := initializeRunRecord(root, target); err != nil {
						t.Fatal(err)
					}
					r := runControls{root, target, sample.revalidate}
					digest, _ := contracts.Digest(target)
					switch mode {
					case "paused", "stopped", "denied":
						action := map[string]string{"paused": "pause", "stopped": "stop", "denied": "deny"}[mode]
						if _, err := r.decide(ctx, b.OperatorUID, 0, digest, controlDigest(action), action); err != nil {
							t.Fatal(err)
						}
						want = "trial_" + mode
					case "corrupt":
						if err := root.WriteFile(runWitness, []byte("broken"), 0600); err != nil {
							t.Fatal(err)
						}
					case "merged", "lost-merge", "pending":
						want = "trial_uncertain"
						rev := controlDigest("merged")
						err := r.perform(ctx, "merge", func() error { return nil }, func() (string, error) {
							if mode == "pending" {
								return "", errRunHold
							}
							return contracts.SHA256([]byte(rev)), nil
						})
						if (err != nil) != (mode == "pending") {
							t.Fatal(err)
						}
						if mode == "merged" {
							if err := j.record("merged", rev); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
			}
			if err := lease.Close(); err != nil {
				t.Fatal(err)
			}
			v, err := old("")
			if mode == "merged" {
				if !errors.Is(err, operator.ErrNoStartupNotice) {
					t.Fatal("verified merge still held", v, err)
				}
				return
			}
			if mode == "corrupt" {
				if !errors.Is(err, errRunHold) {
					t.Fatal("damaged witness", err)
				}
				return
			}
			if err != nil || v.Trial == nil || v.Reason != want || v.Trial.Issue != 7 || v.Acknowledged || v.ReadOnly {
				t.Fatal(v, err)
			}
			if mode == "failed-ci" && (!v.Trial.CIHold.Valid() || v.Trial.References.Valid()) {
				t.Fatal("wrong failure evidence", v.Trial)
			}
			if mode != "before-open" && mode != "failed-ci" && (v.Trial.Head != target.Pull.Head || v.Trial.Policy != target.Policy || v.Trial.Evidence != target.Evidence) {
				t.Fatal(v.Trial)
			}
			if _, err := old(previous.ID); err == nil {
				t.Fatal("old notice acknowledged")
			}
			for _, ack := range []string{v.ID, v.ID, ""} {
				got, err := old(ack)
				if err != nil || got.ID != v.ID || !got.Acknowledged || *got.Trial != *v.Trial {
					t.Fatal(got, err)
				}
			}
			if _, err := providerconfig.Save(ctx, dir, c.Revision, providerconfig.Empty()); err != nil {
				t.Fatal(err)
			}
			if got, err := old(""); err != nil || !got.ReadOnly || got.ID != v.ID {
				t.Fatal(got, err)
			}
			if _, err := old(v.ID); err == nil {
				t.Fatal("revoked receipt accepted")
			}
			if err := os.WriteFile(j.path("admitted"), []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := old(""); err == nil {
				t.Fatal("changed admission")
			}
		})
	}
}

func TestRetainedPublicationProof(t *testing.T) {
	ctx := t.Context()
	dir, c := startupFixture(t)
	saved, err := providerconfig.Save(ctx, dir, "", providerconfig.Empty())
	if err != nil {
		t.Fatal(err)
	}
	b := operator.NoticeBinding{Installation: controlDigest("installed"), Scope: c.Scope, Revision: saved.Revision, OperatorUID: 501, ServiceUID: 502}
	j, err := startTrialJournal(filepath.Join(dir, "trial-50-7"), github.TrialWriteScope{Issue: 7}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	sample, _ := decisionFixture(t, time.Now().Add(time.Hour))
	target := sample.target
	target.Installation = b.Installation
	target.References = contracts.TrialReferences{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "demo", ID: 50}, Application: 17, Code: 81, Security: 82, Checks: [7]string{"51", "52", "53", "54"}}
	a := trialAdmission{Issue: 7, Base: target.Pull.Base, At: time.Now().UTC(), Revision: b.Revision}
	if err := j.record("admitted", a); err != nil {
		t.Fatal(err)
	}
	lease, err := indexTrial(dir, b, 50, a)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err := j.record("opened", target.Pull); err != nil {
		t.Fatal(err)
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := initializeRunRecord(root, target); err != nil {
		t.Fatal(err)
	}
	r := runControls{root, target, sample.revalidate}
	roles := []string{"code", "security", "policy"}
	names := []string{"Codex code review", "Codex Security", contracts.SoloCheckName}
	for i, role := range roles {
		err := r.perform(ctx, role, func() error { return nil }, func() (string, error) {
			tick := time.Now().UTC()
			check := github.Check{ID: uint64(55 + i), Name: names[i], AppID: 17, HeadSHA: target.Pull.Head, Status: "completed", Conclusion: "success", CompletedAt: &tick}
			if e := j.record(role+"-receipt", check); e != nil {
				return "", e
			}
			raw, e := root.ReadFile(role + "-receipt.json")
			return contracts.SHA256(raw), e
		})
		if err != nil {
			t.Fatal(err)
		}
		v := operator.NoticeView{Trial: &operator.TrialNotice{Base: a.Base}}
		if err := projectTrial(ctx, root, b, &v, 50); err != nil {
			t.Fatal(err)
		}
		if v.Trial.References.Checks[i+4] == "" || i < 2 && v.Trial.References.Checks[i+5] != "" {
			t.Fatal("claimed an unobserved check", v.Trial)
		}
	}
	revision := controlDigest("merged")
	if err := r.perform(ctx, "merge", func() error { return nil }, func() (string, error) { return contracts.SHA256([]byte(revision)), nil }); err != nil {
		t.Fatal(err)
	}
	if err := j.record("merged", revision); err != nil {
		t.Fatal(err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	v, err := lookupStartupNotice(ctx, dir, b, "")
	if err != nil || v.Reason != "trial_merged" || !v.ReadOnly || v.Trial.Merged != revision || v.Trial.References.Checks != [7]string{"51", "52", "53", "54", "55", "56", "57"} {
		t.Fatal(v, err)
	}
	if _, err := lookupStartupNotice(ctx, dir, b, v.ID); err == nil {
		t.Fatal("acknowledged history")
	}
	if _, err := claimAnnouncement(ctx, dir, b, v.ID); err == nil {
		t.Fatal("announced routine history")
	}
	if err := root.WriteFile("policy-receipt.json", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupStartupNotice(ctx, dir, b, ""); err == nil {
		t.Fatal("substituted check receipt")
	}
}
