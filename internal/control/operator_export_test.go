package control

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDeliveryEvidenceExportExcludesPrivateFieldsAndUnsafeValues(t *testing.T) {
	scope := contracts.Scope{ProjectID: "fixture-project", RepositoryID: "fixture-repo", SourceID: "fixture-source"}
	base, candidate := strings.Repeat("a", 40), strings.Repeat("b", 40)
	m := contracts.Manifest{SchemaVersion: contracts.Version, Scope: scope, BaseRevision: base,
		DeliverCandidate: true, EpochID: "private-epoch", TaskID: "private-task", SubmissionID: "private-submission"}
	run := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "7d66e55f-398c-4732-9923-b21d0d41e889"}
	a := contracts.Admission{State: "SUCCEEDED", Artifact: &contracts.Artifact{
		RelativePath: "private/evidence.json", SHA256: contracts.SHA256([]byte("evidence"))}}
	notes := contracts.SHA256([]byte("a synthetic reviewer finding"))
	answer := contracts.SHA256([]byte("a synthetic private clarification answer"))
	doc := contracts.EvidenceDocument{Scope: scope, Run: run, BaseRevision: base, Message: "Private prompt canary",
		TaskID: m.TaskID, EpochID: m.EpochID, SubmissionID: m.SubmissionID,
		RequestDigest: contracts.SHA256([]byte("private input manifest")),
		Delivery: &contracts.DeliveryProgress{
			Call: contracts.DeliveryCall{Decision: &contracts.DeliveryDecision{ID: "private-decision", FindingsSHA256: notes}},
			Clarifications: []contracts.ClarificationReceipt{{
				Reply: contracts.ClarificationReply{ID: "private-reply", NotesSHA256: answer},
			}},
			Receipt: &contracts.DeliveryStageResult{Review: &contracts.DeliveryReviewInput{
				CandidateRevision: candidate, File: "private/source/path",
				VerificationSHA256: contracts.SHA256([]byte("verification")),
				Bundle:             contracts.Artifact{RelativePath: "private/bundle", SHA256: contracts.SHA256([]byte("bundle"))},
			}},
		}}
	out := projectEvidence(doc, a)
	if !out.CheckFor(m, run.RunID) || out.Delivery == nil || out.Delivery.CandidateRevision != candidate {
		t.Fatalf("expected a valid delivery export: %+v", out)
	}
	rendered, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"private", "Private prompt", notes, answer, doc.RequestDigest,
		"findings", "clarifications", "relative_path", "message"} {
		if strings.Contains(string(rendered), private) {
			t.Fatalf("rendered export exposed %q: %s", private, rendered)
		}
	}
	legacy := fmt.Sprintf(`{"schema_version":%d,"scope":{"project_id":%q,"repository_id":%q,"source_id":%q},`+
		`"run":{"workflow_id":%q,"run_id":%q},"kind":"delivery","state":"SUCCEEDED","base_revision":%q,`+
		`"evidence_sha256":%q,"delivery":{"candidate_revision":%q,"recorded_verification_sha256":%q,"recorded_bundle_sha256":%q}}`,
		contracts.Version, scope.ProjectID, scope.RepositoryID, scope.SourceID, run.WorkflowID, run.RunID, base,
		a.Artifact.SHA256, candidate, doc.Delivery.Receipt.Review.VerificationSHA256, doc.Delivery.Receipt.Review.Bundle.SHA256)
	if string(rendered) != legacy {
		t.Fatalf("owner export encoding changed: %s", rendered)
	}
	t.Run("service attribution", func(t *testing.T) {
		revision := contracts.SHA256([]byte("service settings revision"))
		doc.Delivery.Call.Decision = nil
		doc.Delivery.Call.ServiceHandoff = &contracts.LocalHandoffDecision{
			Statement: contracts.LocalHandoffStatement{Principal: "review-service", SettingsRevision: revision,
				InstallationID: "private-installation", EnrollmentSHA256: "private-enrollment", PendingSHA256: "private-pending"},
			Signature: "private-service-signature",
		}
		service := projectEvidence(doc, a)
		if !service.CheckFor(m, run.RunID) {
			t.Fatalf("rejected safe service attribution: %+v", service.Delivery)
		}
		raw, err := json.Marshal(service)
		if err != nil {
			t.Fatal(err)
		}
		// The complete wire comparison also detects unrelated private statement fields.
		want := strings.TrimSuffix(legacy, "}}") + fmt.Sprintf(`,"service_principal":"review-service","settings_revision":%q}}`, revision)
		if string(raw) != want {
			t.Fatalf("service export differs from the redacted shape: %s", raw)
		}
		for _, tc := range []struct {
			principal string
			revision  string
		}{
			{"review-service", ""},
			{"", revision},
			{"private/path", revision},
			{"review-service", "revision with spaces"},
		} {
			service.Delivery.ServicePrincipal, service.Delivery.SettingsRevision = tc.principal, tc.revision
			if service.CheckFor(m, run.RunID) {
				t.Fatalf("accepted invalid attribution: %+v", service.Delivery)
			}
		}
		doc.Delivery.Call.ServiceHandoff.Signature = ""
		unsigned := projectEvidence(doc, a)
		if unsigned.Delivery.ServicePrincipal != "" || unsigned.Delivery.SettingsRevision != "" {
			t.Fatal("unsigned service decision was attributed")
		}
	})
	out.Delivery.CandidateRevision = "/path/injected/into/candidate-field"
	if out.CheckFor(m, run.RunID) {
		t.Fatal("a free-text path passed the candidate object ID check")
	}
	out.Delivery.CandidateRevision = candidate
	out.Run.RunID = "prompt-embedded-in-a-run-id"
	if out.CheckFor(m, out.Run.RunID) {
		t.Fatal("a matching but unvalidated run ID passed the export guard")
	}
}

func TestServiceHandoffHistoryCannotAuthorizePublication(t *testing.T) {
	var c Controller
	saved := contracts.Admission{Delivery: &contracts.DeliveryProgress{Call: contracts.DeliveryCall{ServiceHandoff: &contracts.LocalHandoffDecision{}}}}
	err := c.WithReviewedHandoff(t.Context(), contracts.EnrollmentReceipt{}, contracts.Manifest{DeliverCandidate: true}, saved, "", func(context.Context, string, string) error {
		t.Fatal("unexpected access to the restored object directory")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "service handoff history") {
		t.Fatalf("unexpected publication guard: %v", err)
	}
}
