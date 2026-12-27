package control

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// Use a real child process so no deferred cleanup or normal hold handler
// runs between recording a publication and trying to restart the trial.
func TestTrialPublicationCrash(t *testing.T) {
	const crashExit = 79
	scope := contracts.Scope{ProjectID: "factory", RepositoryID: "fixture", SourceID: "github"}
	head := contracts.SHA256([]byte("head"))
	statement := contracts.SHA256([]byte("decision"))
	roles := []string{"code", "security", "policy"}
	names := map[string]string{"code": "Codex code review", "security": "Codex Security", "policy": contracts.SoloCheckName}
	reserve := func(dir, role, revision string) bool {
		t.Helper()
		fresh, err := providerconfig.ReserveReviewCheck(t.Context(), dir, providerconfig.ReviewCheckReservation{
			Scope: scope, Repository: 10, Head: head, AppID: 20, Context: names[role], Settings: revision, Plan: statement,
		})
		if err != nil {
			t.Fatal(err)
		}
		return fresh
	}
	if crash := os.Getenv("NWAF_TEST_TRIAL_CRASH"); crash != "" {
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		snap, err := providerconfig.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		journal, err := startTrialJournal(filepath.Join(dir, "trial"), github.TrialWriteScope{Issue: 1}, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		id := contracts.ReviewPullIdentity{Scope: scope, PullID: 10, PullNumber: 3, Base: contracts.SHA256([]byte("base")), Head: head}
		stages := trialStages{
			guard:   func(context.Context) error { return nil },
			open:    func(context.Context) (contracts.ReviewPullIdentity, error) { return id, nil },
			observe: func(context.Context, contracts.ReviewPullIdentity) error { return nil },
			ready:   func(context.Context) (string, error) { return contracts.SHA256([]byte("proof")), nil },
			decide:  func(context.Context, string) (string, error) { return statement, nil },
			publish: func(_ context.Context, role string) error {
				if !reserve(dir, role, snap.Revision) {
					t.Fatal("duplicate check reservation")
				}
				// Simulate the remote write independently of its local receipt.
				if err := os.WriteFile(filepath.Join(dir, role+".sent"), []byte(head), 0600); err != nil {
					t.Fatal(err)
				}
				if crash == role+"-sent" {
					os.Exit(crashExit)
				}
				return journal.record(role+"-receipt", role)
			},
			record: func(key string, value any) error {
				if err := journal.record(key, value); err != nil {
					return err
				}
				if key == crash {
					os.Exit(crashExit)
				}
				return nil
			},
			gate: func(context.Context, string) error { t.Fatal("unexpected gate"); return nil },
		}
		t.Fatal(stages.run(t.Context()))
	}
	for i, role := range roles {
		for _, point := range []string{role + "-sent", role} {
			t.Run(point, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.Chmod(dir, 0700); err != nil {
					t.Fatal(err)
				}
				cfg := providerconfig.Empty()
				cfg.Repositories = []providerconfig.Repository{{Scope: scope, Allowed: []string{}, Release: &providerconfig.ReleasePolicy{
					Branch: "main", Strategy: "squash", GitHub: &contracts.PublicGitHubRepository{Owner: "fixture", Name: "repo", ID: 10},
					LocalReviews:        &contracts.LocalReviewAuthority{Principal: "owner", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32))},
					IndependentReviewer: &contracts.GitHubReviewer{ID: 2, Login: "owner"},
					Reviews:             &contracts.ReviewProfiles{Solo: true, Code: contracts.ReviewCheck{AppID: 20, Name: names["code"]}, Security: contracts.ReviewCheck{AppID: 20, Name: names["security"]}},
				}}}
				saved, err := providerconfig.Save(t.Context(), dir, "", cfg)
				if err != nil {
					t.Fatal(err)
				}
				exe, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, exe, "-test.run=^TestTrialPublicationCrash$")
				cmd.Dir = dir
				cmd.Env = append(cmd.Environ(), "NWAF_TEST_TRIAL_CRASH="+point)
				out, err := cmd.CombinedOutput()
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
					t.Fatalf("expected abrupt exit: %v %s", err, out)
				}
				path := filepath.Join(dir, "trial")
				if _, err := startTrialJournal(path, github.TrialWriteScope{Issue: 1}, io.Discard); err == nil {
					t.Fatal("consumed journal reopened")
				}
				check := func(file, want string) {
					t.Helper()
					raw, err := os.ReadFile(file)
					if want == "" {
						if !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("unexpected record %s", file)
						}
						return
					}
					if err != nil || string(raw) != want {
						t.Fatalf("missing or changed %s: %v", file, err)
					}
				}
				value := func(s string) string { b, _ := json.Marshal(s); return string(b) + "\n" }
				check(filepath.Join(path, "decision.json"), value(statement))
				for j, r := range roles {
					sent, receipt, record := "", "", ""
					if j <= i {
						sent = head
						if reserve(dir, r, saved.Revision) {
							t.Fatalf("%s could be sent twice", r)
						}
					}
					if j < i || j == i && point == role {
						receipt = value(r)
						record = value(statement)
					}
					check(filepath.Join(dir, r+".sent"), sent)
					check(filepath.Join(path, r+"-receipt.json"), receipt)
					check(filepath.Join(path, r+".json"), record)
				}
				for _, stage := range []string{"held", "verified", "merged"} {
					check(filepath.Join(path, stage+".json"), "")
				}
			})
		}
	}
}

func TestEmptyTrialClaimCannotBeReplayed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "trial")
	if _, err := startTrialJournal(dir, github.TrialWriteScope{Issue: 1}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := startTrialJournal(dir, github.TrialWriteScope{Issue: 1}, io.Discard); err == nil {
		t.Fatal("empty journal replayed")
	}
	contents, err := os.ReadDir(dir)
	if err != nil || len(contents) != 0 {
		t.Fatal("empty claim changed", err)
	}
}

func TestTrialIntentSurvivesReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "trial")
	scope := github.TrialWriteScope{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "docs", ID: 5}, Issue: 9, Publisher: 12, Criteria: contracts.SHA256([]byte("task")), Base: contracts.SHA256([]byte("base")), Branch: "candidate"}
	j, err := startTrialJournal(dir, scope, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	intent := github.TrialWriteIntent{Operation: "pull", TrialWriteScope: scope, Head: contracts.SHA256([]byte("head")), RequestSHA256: contracts.SHA256([]byte("request"))}
	for name, change := range map[string]func(*github.TrialWriteScope){
		"owner":     func(s *github.TrialWriteScope) { s.Repository.Owner = "other" },
		"name":      func(s *github.TrialWriteScope) { s.Repository.Name = "other" },
		"id":        func(s *github.TrialWriteScope) { s.Repository.ID++ },
		"issue":     func(s *github.TrialWriteScope) { s.Issue++ },
		"publisher": func(s *github.TrialWriteScope) { s.Publisher++ },
		"criteria":  func(s *github.TrialWriteScope) { s.Criteria = contracts.SHA256([]byte("changed")) },
		"branch":    func(s *github.TrialWriteScope) { s.Branch = "other" },
		"base":      func(s *github.TrialWriteScope) { s.Base = contracts.SHA256([]byte("moved")) },
	} {
		t.Run(name, func(t *testing.T) {
			wrong := intent
			change(&wrong.TrialWriteScope)
			if j.reserveWrite(wrong) == nil {
				t.Fatal("reserved a different target")
			}
			if _, err := os.Stat(j.path("intent-pull")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("refusal consumed slot", err)
			}
		})
	}
	if err := j.reserveWrite(intent); err != nil {
		t.Fatal(err)
	}
	if _, err := startTrialJournal(dir, scope, io.Discard); err == nil {
		t.Fatal("reopened consumed trial")
	}
	reopened := trialJournal{dir, scope, io.Discard}
	changed := intent
	changed.Head = contracts.SHA256([]byte("another head"))
	if err := reopened.reserveWrite(changed); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrote uncertain intent: %v", err)
	}
	path := j.path("intent-pull")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("missing private record", err)
	}
	data, err := os.ReadFile(path)
	var retained github.TrialWriteIntent
	if err != nil || json.Unmarshal(data, &retained) != nil || retained != intent {
		t.Fatal("lost original intent", err)
	}
}
