package providerconfig

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// A schedule with a fractional-hour offset must not make a retained proposal
// compare unequal to itself after a JSON round trip.
func TestRetainedProposalComparesEqualAcrossReadsInOffsetZone(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skip("time zone data unavailable:", err)
	}
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 100}
	scope := contracts.Scope{ProjectID: "test", RepositoryID: "a", SourceID: "native"}
	policy := ReleasePolicy{GitHub: &repo, Branch: "main", Strategy: "squash",
		Schedule: &PreviewSchedule{EveryWeeks: 1, FirstDate: "2026-12-04", Cutoff: "17:00", TimeZone: "Asia/Kolkata"}}
	config := Empty()
	config.Repositories = []Repository{{Scope: scope, Allowed: []string{}, Release: &policy}}
	settings, err := Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 4, 17, 0, 0, 0, kolkata)
	clock := cutoff.Add(time.Minute)
	now := func() time.Time { return clock }
	proposal := ScheduledProposal{
		SchemaVersion: contracts.Version, Scope: scope, Settings: settings.Revision,
		Window: ReleaseWindow{Number: 1, Cutoff: cutoff}, Repository: repo, Branch: "main",
		Revision: contracts.SHA256([]byte("integration")), PullID: 22, PullNumber: 23,
		PullHead: contracts.SHA256([]byte("head")), MergedAt: cutoff.Add(-time.Minute), ObservedAt: clock,
	}
	saved, created, err := RecordProposal(t.Context(), dir, proposal, now)
	if err != nil || !created {
		t.Fatalf("record proposal: created=%v err=%v", created, err)
	}
	first, err := ReadProposal(dir, scope, cutoff)
	if err != nil || first == nil {
		t.Fatalf("first read: %v", err)
	}
	second, err := ReadProposal(dir, scope, cutoff)
	if err != nil || second == nil {
		t.Fatalf("second read: %v", err)
	}
	if *first != *second || *first != saved {
		t.Fatalf("the same retained proposal compared unequal:\nsaved  %+v\nfirst  %+v\nsecond %+v", saved, *first, *second)
	}
	if !first.Window.Cutoff.Equal(cutoff) {
		t.Fatalf("cutoff instant changed: got %s, want %s", first.Window.Cutoff, cutoff)
	}
	replay, created, err := RecordProposal(t.Context(), dir, proposal, now)
	if err != nil || created || replay != saved {
		t.Fatalf("replay did not return the retained proposal: created=%v err=%v", created, err)
	}
}

// A proposal retained before new records were stored in UTC keeps its stored
// encoding on read, so a selection signed over it still verifies.
func TestLegacyOffsetProposalKeepsItsSignedSelection(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 100}
	scope := contracts.Scope{ProjectID: "test", RepositoryID: "a", SourceID: "native"}
	profiles := contracts.ReviewProfiles{
		Code:     contracts.ReviewCheck{AppID: 20, Name: "Code review"},
		Security: contracts.ReviewCheck{AppID: 21, Name: "Security review"},
	}
	policy := ReleasePolicy{GitHub: &repo, Branch: "main", Strategy: "squash", Reviews: &profiles,
		IndependentReviewer: &contracts.GitHubReviewer{Login: "reviewer", ID: 32},
		CandidateSelector:   &contracts.LocalReviewAuthority{Principal: "selector", PublicKey: base64.StdEncoding.EncodeToString(public)},
		Schedule:            &PreviewSchedule{EveryWeeks: 1, FirstDate: "2026-12-04", Cutoff: "17:00", TimeZone: "UTC"}}
	config := Empty()
	config.Repositories = []Repository{{Scope: scope, Allowed: []string{}, Release: &policy}}
	settings, err := Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	// Earlier records kept the schedule's own offset. Go decodes the
	// machine's own zone to one shared location, so such records compared
	// equal across reads on the machine that wrote them. Fix that machine's
	// zone to a nonzero offset so the stored bytes are not UTC on any host.
	host := time.Local
	time.Local = time.FixedZone("PST", -8*60*60)
	t.Cleanup(func() { time.Local = host })
	cutoff := time.Date(2026, 12, 4, 17, 0, 0, 0, time.Local)
	legacy := ScheduledProposal{
		SchemaVersion: contracts.Version, Scope: scope, Settings: settings.Revision,
		Window: ReleaseWindow{Number: 1, Cutoff: cutoff}, Repository: repo, Branch: "main",
		Revision: contracts.SHA256([]byte("integration")), PullID: 22, PullNumber: 23,
		PullHead: contracts.SHA256([]byte("head")), MergedAt: cutoff.Add(-time.Minute), ObservedAt: cutoff.Add(time.Minute),
	}
	stored, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stored), "-08:00") {
		t.Fatalf("legacy fixture was not stored with its offset: %s", stored)
	}
	root, err := openRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	name, err := proposalName(scope, cutoff)
	if err == nil {
		err = writePrivate(t.Context(), root, name, stored)
	}
	_ = root.Close()
	if err != nil {
		t.Fatal(err)
	}
	// The operator signed the selection over the proposal as it was stored.
	plan, err := PlanCandidateSelection(legacy, "selector", 30, 31)
	if err != nil {
		t.Fatal(err)
	}
	message, err := base64.StdEncoding.Strict().DecodeString(plan.Message)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := json.Marshal(SignedCandidateSelection{Selection: plan.Selection,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, message))})
	if err != nil {
		t.Fatal(err)
	}

	read, err := ReadProposal(dir, scope, cutoff)
	if err != nil || read == nil {
		t.Fatalf("read legacy proposal: %v", err)
	}
	if again, err := json.Marshal(*read); err != nil || string(again) != string(stored) {
		t.Fatalf("readback changed the stored encoding:\nstored %s\nread   %s", stored, again)
	}
	var record SignedCandidateSelection
	if err := json.Unmarshal(signed, &record); err != nil {
		t.Fatal(err)
	}
	if err := verifyCandidateSelection(record, policy, *read); err != nil {
		t.Fatalf("a selection signed over a legacy proposal no longer verifies: %v", err)
	}
}
