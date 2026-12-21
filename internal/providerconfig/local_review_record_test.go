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
	statement.Input.Acceptance = &reviewevidence.AcceptanceReview{Version: "1", ProvenanceSHA256: digest, CompletionSHA256: digest, CriteriaSHA256: digest, Disposition: statement.Input.Code.Disposition}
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
	target := contracts.MergedReviewTarget{Scope: scope, Repository: repo, PullID: 30, PullNumber: 5, HeadSHA: head, MergedAt: now.Add(-time.Minute), Profiles: contracts.ReviewProfiles{Solo: true}}
	if got, err := RetainedReviewDigest(dir, snapshot, target, "b00", now); err != nil || got != "" {
		t.Fatal("negative decision inherited", got, err)
	}
	accepted := statement
	accepted.ReviewedAt = now.Add(-90 * time.Second)
	accepted.Input.Security.Disposition = accepted.Input.Code.Disposition
	if err := RetainLocalReview(t.Context(), dir, sign(accepted), now); err != nil {
		t.Fatal(err)
	}
	want, err := contracts.Digest(accepted)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := RetainedReviewDigest(dir, snapshot, target, "b00", now); err != nil || got != want {
		t.Fatal("wrong digest", got, err)
	}
	if got, err := RetainedReviewDigest(dir, snapshot, target, "b01", now); err != nil || got != "" {
		t.Fatal("changed base", got, err)
	}
	early := target
	early.MergedAt = now.Add(-3 * time.Minute)
	if got, err := RetainedReviewDigest(dir, snapshot, early, "b00", now); err != nil || got != "" {
		t.Fatal("late signature", got, err)
	}
	other := snapshot
	other.Revision = contracts.SHA256([]byte("different settings"))
	if got, err := RetainedReviewDigest(dir, other, target, "b00", now); err != nil || got != "" {
		t.Fatal("different settings", got, err)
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

// After the owner rotates the local review key, the record signed by the old
// key can no longer be verified. A fresh disposition from the new key must be
// retainable, and the old record must stay on disk for audit.
func TestRetainLocalReviewAfterSignerRotation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	scope := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "repo", ID: 10}
	configure := func(previous string, public ed25519.PublicKey) Snapshot {
		t.Helper()
		config := Empty()
		config.Repositories = []Repository{{Scope: scope, Allowed: []string{}, Release: &ReleasePolicy{
			Branch: "main", Strategy: "squash", GitHub: &repo,
			LocalReviews: &contracts.LocalReviewAuthority{Principal: "operator", PublicKey: base64.StdEncoding.EncodeToString(public)},
		}}}
		snapshot, err := Save(t.Context(), dir, previous, config)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	now := time.Date(2026, 12, 6, 10, 30, 0, 0, time.UTC)
	digest := contracts.SHA256([]byte("private evidence"))
	head := contracts.SHA256([]byte("head"))
	review := func(settings string, reviewedAt time.Time, outcome string, private ed25519.PrivateKey) reviewevidence.VerifiedLocalReview {
		t.Helper()
		statement := reviewevidence.LocalReviewStatement{SchemaVersion: contracts.Version, Purpose: "nwaf-local-review-disposition",
			Repository: repo, Settings: settings, Principal: "operator", ReviewedAt: reviewedAt,
			CodeSHA256: digest, SecuritySHA256: digest}
		statement.Input.Pull = contracts.ReviewPullIdentity{Scope: scope, PullID: 30, PullNumber: 5, Base: "b00", Head: head}
		statement.Input.Code.Disposition = reviewevidence.ReviewDisposition{Outcome: outcome, NotesSHA256: digest}
		statement.Input.Security.Disposition = reviewevidence.ReviewDisposition{Outcome: "accepted", NotesSHA256: digest}
		raw, err := json.Marshal(statement)
		if err != nil {
			t.Fatal(err)
		}
		return reviewevidence.VerifiedLocalReview{Statement: statement, Raw: raw, Signature: ed25519.Sign(private, raw)}
	}

	oldPublic, oldPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	first := configure("", oldPublic)
	if err := RetainLocalReview(t.Context(), dir, review(first.Revision, now.Add(-time.Minute), "changes_required", oldPrivate), now); err != nil {
		t.Fatal(err)
	}

	newPublic, newPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	rotated := configure(first.Revision, newPublic)
	// The new review may even carry an earlier time than the unverifiable one.
	if err := RetainLocalReview(t.Context(), dir, review(rotated.Revision, now.Add(-2*time.Minute), "accepted", newPrivate), now); err != nil {
		t.Fatalf("fresh disposition after signer rotation was refused: %v", err)
	}
	proposal := ScheduledProposal{Scope: scope, Repository: repo, Settings: rotated.Revision,
		PullID: 30, PullHead: head, PullNumber: 5, MergedAt: now}
	display, err := ReadLocalReview(dir, rotated, proposal, now)
	if err != nil || display == nil || display.Code != "accepted" {
		t.Fatalf("readback did not show the rotated authority's disposition: %+v, %v", display, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	audit := 0
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "-superseded-") {
			audit++
		}
	}
	if audit != 1 {
		t.Fatalf("expected the old record kept once for audit, found %d", audit)
	}
	// A newer record the current key signed must not be displaced by an
	// overlapping retain whose clock is still behind it, even though that
	// stale clock makes the newer record look future-dated.
	newest := now.Add(time.Minute)
	if err := RetainLocalReview(t.Context(), dir, review(rotated.Revision, newest, "accepted", newPrivate), newest); err != nil {
		t.Fatal(err)
	}
	if err := RetainLocalReview(t.Context(), dir, review(rotated.Revision, now.Add(-time.Second), "changes_required", newPrivate), now); !errors.Is(err, ErrConflict) {
		t.Fatalf("a stale clock let an older disposition replace a newer one: %v", err)
	}
	if display, err := ReadLocalReview(dir, rotated, proposal, newest); err != nil || display == nil || display.Code != "accepted" {
		t.Fatalf("the newer disposition was lost: %+v, %v", display, err)
	}
	// An older disposition from the current key still cannot displace a
	// record that the current key verifies.
	if err := RetainLocalReview(t.Context(), dir, review(rotated.Revision, now.Add(-3*time.Minute), "changes_required", newPrivate), now); !errors.Is(err, ErrConflict) {
		t.Fatalf("older disposition replaced a verifiable record: %v", err)
	}
}
