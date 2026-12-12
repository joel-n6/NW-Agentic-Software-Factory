package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
)

func TestDraftCreateRequiresInstalledLauncherAndRedactsArguments(t *testing.T) {
	const privateArgument = "test-private-argument"
	digest := strings.Repeat("6", 64)
	args := []string{"draft-create", "--enrollment", "enrollment.json", "--receipt", "receipt.json", "--manifest", "manifest.json",
		"--checkpoint", "checkpoint.json", "--candidate-root", "/fixture/candidate", "--intent", "intent.json", "--approval",
		"approval.json", "--approval-sha256", digest}
	for _, test := range []struct {
		extra       []string
		wantMessage string
	}{
		{wantMessage: "installed factory launcher"},
		{extra: []string{"--" + privateArgument}, wantMessage: "supply --enrollment"},
		{extra: []string{"--app-jwt-stdin", privateArgument}, wantMessage: "supply --enrollment"},
	} {
		var out, diagnostic bytes.Buffer
		code := run(t.Context(), append(append([]string{}, args...), test.extra...), &out, &diagnostic)
		if code == 0 || out.Len() != 0 || !strings.Contains(diagnostic.String(), test.wantMessage) || strings.Contains(diagnostic.String(), privateArgument) {
			t.Errorf("unexpected result: exit %d, stdout %q, diagnostic %q", code, &out, &diagnostic)
		}
	}
}

func TestDraftCreatePinsApprovalAndIntentBeforeOpeningEnrollment(t *testing.T) {
	root := t.TempDir()
	approvalPath := filepath.Join(root, "approval.json")
	intentPath := filepath.Join(root, "intent.json")
	approval := control.PublicationApproval{IntentSHA256: contracts.SHA256([]byte("{}"))}
	reviewed, err := json.Marshal(approval)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(approvalPath, reviewed, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(intentPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{contracts.SHA256(append(append([]byte{}, reviewed...), '\n')), contracts.SHA256(reviewed)} {
		args := []string{"--enrollment", "/unused", "--receipt", "/unused", "--manifest", "/unused", "--checkpoint", "/unused",
			"--candidate-root", "/unused", "--intent", intentPath, "--approval", approvalPath, "--approval-sha256", hash, "--app-jwt-stdin"}
		_, err := createPublicationCommand(t.Context(), "draft-create", args, &bytes.Buffer{}, nil, &control.Installation{ID: strings.Repeat("6", 64)})
		if err == nil || err.Error() != "conflict: input differs from the reviewed SHA-256 digest" {
			t.Errorf("unexpected refusal: %v", err)
		}
	}
}

func TestBranchAndDraftRequireSeparateOwnerApprovals(t *testing.T) {
	for _, test := range []struct {
		effect string
		draft  bool
		branch bool
	}{
		{"", true, false},
		{"draft", true, false},
		{"push", false, true},
		{"merge", false, false},
	} {
		approval := control.PublicationApproval{Effect: test.effect}
		if approval.Authorizes("draft-create") != test.draft || approval.Authorizes("branch-create") != test.branch {
			t.Errorf("approval for %q crossed the operation boundary", test.effect)
		}
	}
}

func TestDraftApprovalBindsInstalledHandoff(t *testing.T) {
	now := time.Date(2026, 12, 3, 17, 0, 0, 0, time.UTC)
	base := strings.Repeat("1", 40)
	head := strings.Repeat("2", 40)
	scope := contracts.Scope{ProjectID: "project", RepositoryID: "target", SourceID: "fixture"}
	e := contracts.Enrollment{SchemaVersion: contracts.Version, Scope: scope, EpochID: "epoch",
		IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), BaseRevision: base,
		RepositoryPath: "/fixture/repo", EvidenceRoot: "/fixture/evidence", Namespace: "default",
		TaskQueue: contracts.ExpectedTaskQueue("/fixture/evidence"), TemporalAddress: "127.0.0.1:7233"}
	enrollmentDigest, err := contracts.Digest(e)
	if err != nil {
		t.Fatal(err)
	}
	installed := strings.Repeat("a", 64)
	receipt := contracts.EnrollmentReceipt{SchemaVersion: contracts.Version, EnrollmentDigest: enrollmentDigest, InstallationID: installed,
		NamespaceID: "namespace", WorkflowID: "enrollment", RunID: "parent", State: "ACTIVE"}
	run := contracts.RunRef{WorkflowID: "delivery", RunID: "child"}
	evidenceDigest := strings.Repeat("3", 64)
	saved := contracts.Admission{SchemaVersion: contracts.Version, State: "SUCCEEDED", Scope: scope, EpochID: e.EpochID, Run: run,
		Artifact: &contracts.Artifact{SHA256: evidenceDigest},
		Delivery: &contracts.DeliveryProgress{State: "SUCCEEDED", Call: contracts.DeliveryCall{
			Stage: contracts.DeliveryHandoff, Run: run, BaseRevision: base, Candidate: head,
		}}}
	intent := github.DraftIntent{SchemaVersion: contracts.Version, AppBotID: 74, Marker: strings.Repeat("4", 64),
		Target: github.Target{SchemaVersion: contracts.Version, Scope: scope, EnrollmentSHA256: enrollmentDigest,
			Owner: "owner", Repository: "fixture", RepositoryID: 53, HeadRepositoryID: 53, BaseBranch: "main",
			BaseSHA: base, HeadBranch: "factory-fixture/change", HeadSHA: head, CheckName: "Factory fixture draft",
			CheckAppID: 15368, Deadline: now.Add(2 * time.Minute)}}
	valid := control.PublicationApproval{SchemaVersion: contracts.Version, InstallationID: installed, NamespaceID: receipt.NamespaceID,
		EnrollmentRun: contracts.RunRef{WorkflowID: receipt.WorkflowID, RunID: receipt.RunID}, Run: run, HandoffEvidenceSHA256: evidenceDigest,
		IntentSHA256: strings.Repeat("5", 64), AppInstallation: github.AppInstallationTarget{
			SchemaVersion: contracts.Version, AppID: 68, InstallationID: 69, AccountID: 70,
		}, ApprovedAt: now, ExpiresAt: now.Add(3 * time.Minute),
		EffectiveActionsReviewed: true, NoPublisherBypass: true, ExclusiveRefCustody: true}
	if err := valid.Validate(installed, e, receipt, saved, intent); err != nil {
		t.Fatalf("valid approval refused: %v", err)
	}
	parent := strings.Repeat("c", len(base))
	repaired := saved
	repaired.DraftRepair = &contracts.DraftRepair{OriginalReview: contracts.DeliveryReviewInput{CandidateRevision: parent}}
	for _, match := range []struct {
		handoff  contracts.Admission
		parent   string
		accepted bool
	}{
		{repaired, parent, true},
		{repaired, "", false},
		{repaired, strings.Repeat("d", len(base)), false},
		{saved, parent, false},
	} {
		i := intent
		i.RepairParentSHA = match.parent
		if err := valid.Validate(installed, e, receipt, match.handoff, i); (err == nil) != match.accepted {
			t.Fatalf("unexpected result for parent %q: %v", match.parent, err)
		}
	}
	if !valid.Current(now) || valid.Current(now.Add(-time.Nanosecond)) || valid.Current(valid.ExpiresAt) {
		t.Fatal("invalid approval window boundaries")
	}
	for _, test := range []struct {
		name   string
		change func(*control.PublicationApproval, *github.DraftIntent)
	}{
		{"other installation", func(a *control.PublicationApproval, _ *github.DraftIntent) {
			a.InstallationID = strings.Repeat("b", 64)
		}},
		{"other namespace", func(a *control.PublicationApproval, _ *github.DraftIntent) { a.NamespaceID = "other" }},
		{"other enrollment", func(a *control.PublicationApproval, _ *github.DraftIntent) { a.EnrollmentRun.RunID = "other" }},
		{"other delivery", func(a *control.PublicationApproval, _ *github.DraftIntent) { a.Run.RunID = "other" }},
		{"other evidence", func(a *control.PublicationApproval, _ *github.DraftIntent) {
			a.HandoffEvidenceSHA256 = strings.Repeat("b", 64)
		}},
		{"other candidate", func(_ *control.PublicationApproval, i *github.DraftIntent) {
			i.Target.HeadSHA = strings.Repeat("b", 40)
		}},
		{"other enrollment source", func(_ *control.PublicationApproval, i *github.DraftIntent) { i.Target.Scope.SourceID = "other" }},
		{"unproved Actions policy", func(a *control.PublicationApproval, _ *github.DraftIntent) { a.EffectiveActionsReviewed = false }},
		{"unproved bypass controls", func(a *control.PublicationApproval, _ *github.DraftIntent) { a.NoPublisherBypass = false }},
		{"unproved ref custody", func(a *control.PublicationApproval, _ *github.DraftIntent) { a.ExclusiveRefCustody = false }},
		{"unbound App", func(a *control.PublicationApproval, _ *github.DraftIntent) { a.AppInstallation.InstallationID = 0 }},
		{"excessive window", func(a *control.PublicationApproval, _ *github.DraftIntent) { a.ExpiresAt = now.Add(6 * time.Minute) }},
		{"target after the approved expiry", func(_ *control.PublicationApproval, i *github.DraftIntent) {
			i.Target.Deadline = now.Add(4 * time.Minute)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, i := valid, intent
			test.change(&a, &i)
			if err := a.Validate(installed, e, receipt, saved, i); err == nil {
				t.Fatal("invalid publication approval was accepted")
			}
		})
	}
}

func TestBranchPreflightRequiresPinsAndRefusesWriteFlags(t *testing.T) {
	base := []string{"--enrollment", "/unused", "--receipt", "/unused", "--manifest", "/unused", "--checkpoint", "/unused",
		"--candidate-root", "/unused", "--intent", "/unused"}
	for _, test := range []struct {
		extra   []string
		message string
	}{
		{message: "requires --intent-sha256 and --installation"},
		{extra: []string{"--app-jwt-stdin"}, message: "supply --enrollment"},
		{extra: []string{"--approval", "/unused"}, message: "supply --enrollment"},
	} {
		_, err := createPublicationCommand(t.Context(), "branch-preflight", append(append([]string{}, base...), test.extra...),
			&bytes.Buffer{}, nil, &control.Installation{ID: strings.Repeat("6", 64)})
		if err == nil || !strings.Contains(err.Error(), test.message) {
			t.Fatalf("unexpected preflight result: %v", err)
		}
	}
}
