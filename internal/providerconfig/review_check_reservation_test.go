package providerconfig

import (
	"encoding/base64"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReviewCheckReservationFencesSameHeadAcrossSettingsSaves(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	scope := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}
	config := Empty()
	publicKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	config.Repositories = []Repository{{Scope: scope, Allowed: []string{}, Release: &ReleasePolicy{
		Branch: "main", Strategy: "squash", GitHub: &contracts.PublicGitHubRepository{Owner: "fixture", Name: "repo", ID: 10},
		LocalReviews: &contracts.LocalReviewAuthority{Principal: "operator", PublicKey: publicKey},
		Reviews: &contracts.ReviewProfiles{Code: contracts.ReviewCheck{AppID: 20, Name: "Code review"},
			Security: contracts.ReviewCheck{AppID: 20, Name: "Security review"}},
	}}}
	old, err := Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	intent := ReviewCheckReservation{Scope: scope, Repository: 10, AppID: 20, Context: "Code review",
		Head: contracts.SHA256([]byte("head")), Plan: contracts.SHA256([]byte("plan")), Settings: old.Revision}
	var workers sync.WaitGroup
	results := make(chan bool, 2)
	for range 2 {
		workers.Go(func() {
			got, err := ReserveReviewCheck(t.Context(), dir, intent)
			if err != nil {
				t.Error(err)
			}
			results <- got
		})
	}
	workers.Wait()
	if (<-results) == (<-results) {
		t.Fatal("exactly one writer must reserve the check")
	}
	current, err := Save(t.Context(), dir, old.Revision, config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReserveReviewCheck(t.Context(), dir, intent); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale settings were accepted: %v", err)
	}
	intent.Settings, intent.Plan = current.Revision, contracts.SHA256([]byte("new plan"))
	if got, err := ReserveReviewCheck(t.Context(), dir, intent); got || err != nil {
		t.Fatalf("an edited plan reserved a second write: %t %v", got, err)
	}
	intent.Context = "Security review"
	if got, err := ReserveReviewCheck(t.Context(), dir, intent); !got || err != nil {
		t.Fatalf("a distinct protected check could not be reserved: %t %v", got, err)
	}
}

func TestSoloReservationOnlyForConfiguredReviewApp(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	scope := contracts.Scope{ProjectID: "factory", RepositoryID: "repo", SourceID: "github"}
	cfg := Empty()
	policy := &ReleasePolicy{Branch: "main", Strategy: "squash", GitHub: &contracts.PublicGitHubRepository{Owner: "fixture", Name: "repo", ID: 10},
		LocalReviews: &contracts.LocalReviewAuthority{Principal: "owner", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32))},
		Reviews:      &contracts.ReviewProfiles{Code: contracts.ReviewCheck{AppID: 20, Name: "Code"}, Security: contracts.ReviewCheck{AppID: 20, Name: "Security"}}}
	cfg.Repositories = []Repository{{Scope: scope, Allowed: []string{}, Release: policy}}
	snap, err := Save(t.Context(), dir, "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	intent := ReviewCheckReservation{Scope: scope, Repository: 10, Head: contracts.SHA256([]byte("head")), Plan: contracts.SHA256([]byte("plan")), AppID: 20, Context: contracts.SoloCheckName, Settings: snap.Revision}
	if _, err = ReserveReviewCheck(t.Context(), dir, intent); !errors.Is(err, ErrDenied) {
		t.Fatal("unexpected default policy", err)
	}
	policy.Reviews.Solo = true
	if policy.valid() {
		t.Fatal("missing human identity")
	}
	policy.IndependentReviewer = &contracts.GitHubReviewer{ID: 2, Login: "owner"}
	snap, err = Save(t.Context(), dir, snap.Revision, cfg)
	if err != nil {
		t.Fatal(err)
	}
	intent.Settings = snap.Revision
	intent.AppID = 21
	if _, err = ReserveReviewCheck(t.Context(), dir, intent); !errors.Is(err, ErrDenied) {
		t.Fatal("unexpected review App", err)
	}
	intent.AppID = 20
	for _, want := range []bool{true, false} {
		if ok, err := ReserveReviewCheck(t.Context(), dir, intent); ok != want || err != nil {
			t.Fatal(ok, err)
		}
	}
}
