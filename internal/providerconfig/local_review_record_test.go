package providerconfig

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/reviewevidence"
)

func TestRetainedLocalReviewReadbackBindsExactProposal(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "repo", ID: 10}
	config := Empty()
	config.Repositories = []Repository{{Scope: scope, Allowed: []string{}, Release: &ReleasePolicy{
		Branch: "main", Strategy: "squash", GitHub: &repo,
		LocalReviews: &contracts.LocalReviewAuthority{Principal: "operator", PublicKey: base64.StdEncoding.EncodeToString(public)},
	}}}
	snapshot, err := Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 10, 30, 0, 0, time.UTC)
	digest := contracts.SHA256([]byte("private evidence"))
	head := contracts.SHA256([]byte("head"))
	statement := reviewevidence.LocalReviewStatement{SchemaVersion: contracts.Version, Purpose: "nwaf-local-review-disposition",
		Repository: repo, Settings: snapshot.Revision, Principal: "operator", ReviewedAt: now.Add(-2 * time.Minute),
		CodeSHA256: digest, SecuritySHA256: digest}
	statement.Input.Pull = contracts.ReviewPullIdentity{Scope: scope, PullID: 30, PullNumber: 5, Base: "b00", Head: head}
	statement.Input.Code.Disposition = reviewevidence.ReviewDisposition{Outcome: "accepted", NotesSHA256: digest}
	statement.Input.Security.Disposition = reviewevidence.ReviewDisposition{Outcome: "changes_required", NotesSHA256: digest}
	sign := func(statement reviewevidence.LocalReviewStatement) reviewevidence.VerifiedLocalReview {
		t.Helper()
		raw, err := json.Marshal(statement)
		if err != nil {
			t.Fatal(err)
		}
		return reviewevidence.VerifiedLocalReview{Statement: statement, Raw: raw, Signature: ed25519.Sign(private, raw)}
	}
	review := sign(statement)
	if err := RetainLocalReview(t.Context(), dir, review, now); err != nil {
		t.Fatal(err)
	}
	if err := RetainLocalReview(t.Context(), dir, review, now); err != nil {
		t.Fatalf("retrying exact disposition should succeed: %v", err)
	}
	proposal := ScheduledProposal{Scope: scope, Repository: repo, Settings: snapshot.Revision,
		PullID: 30, PullHead: head, PullNumber: 5, MergedAt: now.Add(-time.Minute)}
	display, err := ReadLocalReview(dir, snapshot, proposal, now)
	if err != nil || display == nil || display.State != "recorded" ||
		display.Code != "accepted" || display.Security != "changes_required" || display.PullHead != head {
		t.Fatalf("unexpected display summary: %+v, %v", display, err)
	}
	raw, err := json.Marshal(display)
	if err != nil || strings.Contains(string(raw), digest) || strings.Contains(string(raw), "signature") {
		t.Fatal("console DTO exposed private fields")
	}
	foreign := proposal
	foreign.PullHead = "1234"
	if result, err := ReadLocalReview(dir, snapshot, foreign, now); result != nil || err != nil {
		t.Fatalf("foreign PR head inherited review: %+v, %v", result, err)
	}
	older := statement
	older.ReviewedAt = older.ReviewedAt.Add(-time.Second)
	if err := RetainLocalReview(t.Context(), dir, sign(older), now); !errors.Is(err, ErrConflict) {
		t.Fatalf("older disposition replaced newer record: %v", err)
	}
	later := statement
	later.ReviewedAt = now
	if err := RetainLocalReview(t.Context(), dir, sign(later), now); err != nil {
		t.Fatal(err)
	}
	display, err = ReadLocalReview(dir, snapshot, proposal, now)
	if err != nil || display == nil || display.State != "recorded_after_merge" {
		t.Fatalf("late review lost its timing label: %+v, %v", display, err)
	}
}
