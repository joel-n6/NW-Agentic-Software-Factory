package contracts

import (
	"strings"
	"testing"
)

func TestOperatorReviewSourceChecksExactRequest(t *testing.T) {
	m := Manifest{SchemaVersion: Version, DeliverCandidate: true, EpochID: "epoch",
		TaskID: "task", SubmissionID: "one", BaseRevision: strings.Repeat("a", 64),
		Scope: Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "native"}}
	build := func() OperatorReviewSource {
		s := OperatorReviewSource{
			SchemaVersion: Version, Scope: m.Scope,
			Run:    RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-0123-4123-8234-0123456789ab"},
			Before: "print('before')\n", After: "print('after')\n",
			Review: DeliveryReviewInput{
				BaseRevision: m.BaseRevision, CandidateRevision: strings.Repeat("b", 64),
				Tree: strings.Repeat("c", 64), File: "scripts/command.py",
				ProposalSHA256: strings.Repeat("1", 64), VerificationSHA256: strings.Repeat("2", 64),
				ObservedSHA256: strings.Repeat("3", 64),
				Bundle:         Artifact{RelativePath: "scope/attempt/bundle", Size: 10, SHA256: strings.Repeat("4", 64)},
			},
		}
		s.Review.BlobSHA256 = SHA256([]byte(s.After))
		s.BeforeSHA256 = SHA256([]byte(s.Before))
		s.RequestSHA256, _ = Digest(m)
		s.EvidenceSHA256, _ = Digest(s.Review)
		return s
	}
	original := build()
	if !original.CheckFor(m, original.Run.RunID, original.EvidenceSHA256) {
		t.Fatal("the exact approved review was rejected")
	}
	for name, mutate := range map[string]func(*OperatorReviewSource){
		"foreign scope":        func(s *OperatorReviewSource) { s.Scope.ProjectID = "peer" },
		"foreign child":        func(s *OperatorReviewSource) { s.Run.RunID = "01234567-0123-4123-8234-0123456789ac" },
		"foreign workflow":     func(s *OperatorReviewSource) { s.Run.WorkflowID = "peer" },
		"different manifest":   func(s *OperatorReviewSource) { s.RequestSHA256 = strings.Repeat("0", 64) },
		"wrong evidence":       func(s *OperatorReviewSource) { s.EvidenceSHA256 = strings.Repeat("0", 64) },
		"changed before":       func(s *OperatorReviewSource) { s.Before += "\n" },
		"changed after":        func(s *OperatorReviewSource) { s.After += "\n" },
		"changed review input": func(s *OperatorReviewSource) { s.Review.VerificationSHA256 = strings.Repeat("5", 64) },
		"invalid source": func(s *OperatorReviewSource) {
			s.Before = "\x01"
			s.BeforeSHA256 = SHA256([]byte(s.Before))
		},
		"oversized source": func(s *OperatorReviewSource) {
			s.Before = strings.Repeat("x", MaxCandidateCheckSource+1)
			s.BeforeSHA256 = SHA256([]byte(s.Before))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := original
			mutate(&s)
			if s.CheckFor(m, original.Run.RunID, original.EvidenceSHA256) {
				t.Fatal("an altered source response was accepted")
			}
		})
	}
	for name, mutate := range map[string]func(*DeliveryReviewInput){
		"unapproved path syntax": func(r *DeliveryReviewInput) { r.File = "../command.py" },
		"same candidate and base": func(r *DeliveryReviewInput) {
			r.CandidateRevision = r.BaseRevision
		},
		"mixed object format": func(r *DeliveryReviewInput) { r.Tree = strings.Repeat("a", 40) },
		"invalid bundle":      func(r *DeliveryReviewInput) { r.Bundle.RelativePath = "/private/bundle" },
	} {
		t.Run(name, func(t *testing.T) {
			s := original
			mutate(&s.Review)
			s.EvidenceSHA256, _ = Digest(s.Review)
			if s.CheckFor(m, s.Run.RunID, s.EvidenceSHA256) {
				t.Fatal("an invalid review input was accepted even though its digest matched")
			}
		})
	}
}
