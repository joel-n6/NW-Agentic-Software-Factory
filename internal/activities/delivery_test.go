package activities

import (
	"context"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type deliveryProbe struct{ calls int }

func (p *deliveryProbe) Advance(_ context.Context, _ contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
	p.calls++
	return contracts.DeliveryStageResult{}, nil
}

func TestHistoricalServiceHandoffDoesNotDispatch(t *testing.T) {
	p := &deliveryProbe{}
	h := contracts.SHA256([]byte("synthetic"))
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	target := Delivery{Runner: p, Scope: contracts.Scope{ProjectID: "test", RepositoryID: "one", SourceID: "github"},
		ConfigSHA256: h, BaseRevision: h, File: contracts.RepairTrialFile, TaskSHA256: h}
	c := contracts.DeliveryCall{Stage: contracts.DeliveryHandoff, Scope: target.Scope, ConfigSHA256: h, RequestSHA256: h,
		Run: contracts.RunRef{WorkflowID: "run", RunID: "one"}, File: target.File, TaskSHA256: h, BaseRevision: h,
		Attempt: 1, IssuedAt: now, Deadline: now.Add(time.Minute), Predecessor: h, Candidate: contracts.SHA256([]byte("next"))}
	c.ServiceHandoff = &contracts.LocalHandoffDecision{Signature: "synthetic", Statement: contracts.LocalHandoffStatement{
		Purpose: "nwaf-local-handoff-v1", Principal: "service", SettingsRevision: h, PendingSHA256: h, EvidenceSHA256: h, BundleSHA256: h,
		Scope: c.Scope, Run: c.Run, Attempt: c.Attempt, ManifestSHA256: h, BaseRevision: h, ParentRevision: h, Candidate: c.Candidate, AuthorizedAt: now, Deadline: c.Deadline}}
	if err := c.Validate(); err != nil {
		t.Fatal("fixture must pass structural validation", err)
	}
	for _, action := range []string{contracts.DeliveryStart, contracts.DeliveryObserve, contracts.DeliveryCancel} {
		if _, err := target.Advance(t.Context(), contracts.DeliveryStep{Call: c, Action: action}); err == nil || p.calls != 0 {
			t.Fatal("reader enabled live dispatch", action)
		}
	}
}

type evidenceProbe struct{ writes int }

func (p *evidenceProbe) Write(context.Context, contracts.EvidenceDocument) (contracts.Artifact, error) {
	p.writes++
	return contracts.Artifact{}, nil
}

func TestServiceHandoffCannotUseGenericEvidenceWriter(t *testing.T) {
	store := new(evidenceProbe)
	a := Activities{Store: store, EvidenceRoot: "fixture"}
	input := contracts.EvidenceWrite{EvidenceRoot: a.EvidenceRoot, Document: contracts.EvidenceDocument{
		Delivery: &contracts.DeliveryProgress{Call: contracts.DeliveryCall{ServiceHandoff: &contracts.LocalHandoffDecision{}}},
	}}
	if _, err := a.WriteEvidence(t.Context(), input); err == nil || store.writes != 0 {
		t.Fatal("service evidence reached the generic writer")
	}
}
