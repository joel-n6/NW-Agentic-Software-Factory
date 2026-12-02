package control

import (
	"errors"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestClampDeliveryBindsExactReviewedSource(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	source := contracts.Enrollment{
		SchemaVersion: contracts.Version, Scope: contracts.Scope{ProjectID: "test-project", RepositoryID: "renamed", SourceID: "test-source"},
		EpochID: "first", IssuedAt: issued, ExpiresAt: issued.Add(time.Hour), RepositoryPath: "/fixture/a",
		BaseRevision: "supported-synthetic-base", Namespace: "default", TemporalAddress: "127.0.0.1:7233", EvidenceRoot: "/fixture/evidence",
	}
	source.TaskQueue = contracts.ExpectedTaskQueue(source.EvidenceRoot)
	cfg := ClampDeliveryConfig{SourceEnrollment: source}
	if err := cfg.checkSource(source); err != nil {
		t.Fatal(err)
	}
	bound := source
	bound.Delivery = &contracts.DeliveryTarget{ConfigSHA256: contracts.SHA256([]byte("reviewed config"))}
	bound.TaskQueue = contracts.ExpectedDeliveryTaskQueue(bound.EvidenceRoot, bound.Scope, *bound.Delivery)
	if err := cfg.checkSource(bound); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*contracts.Enrollment)
	}{
		{"same-name foreign checkout", func(e *contracts.Enrollment) { e.RepositoryPath = "/fixture/b" }},
		{"same checkout different project", func(e *contracts.Enrollment) { e.Scope.ProjectID = "foreign" }},
		{"base changed", func(e *contracts.Enrollment) { e.BaseRevision = "foreign-base" }},
		{"epoch changed", func(e *contracts.Enrollment) { e.EpochID = "foreign" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			foreign := source
			test.change(&foreign)
			var rejected *contracts.Error
			if err := cfg.checkSource(foreign); !errors.As(err, &rejected) || rejected.Code != contracts.CodeConflict {
				t.Fatalf("expected exact source conflict, got %v", err)
			}
		})
	}
}
