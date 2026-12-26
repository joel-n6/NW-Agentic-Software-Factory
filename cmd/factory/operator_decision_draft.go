package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

// Only the live owner-socket report can produce a draft. No file or console
// export is accepted as input. Keep the draft separate from the report.
func decisionDraftEvidence(ctx context.Context, socket string, m contracts.Manifest, report taskReviewSummary) (string, error) {
	hold := contracts.Reject(contracts.CodeConflict, "a decision draft requires an open verified review or a confirmed failure eligible for repair")
	if report.RecordedState != "WAITING_DECISION" {
		return "", hold
	}
	if report.Decision == "awaiting_owner_review" && report.Diff.Access == "review-source" {
		return report.Diff.ReviewEvidenceSHA256, nil
	}

	// A corroborated failure is still a hold for handoff. Only the owner's
	// current action list can establish an open repair opportunity.
	if report.Stage != contracts.DeliveryVerify || report.Attempt != 1 {
		return "", hold
	}
	var evidence string
	for _, check := range report.Checks {
		if check.Name == behavioralVerifierCheck && check.Status == "failed" {
			evidence = check.EvidenceSHA256
		}
	}
	if !contracts.IsDigest(evidence) {
		return "", hold
	}
	for after := ""; ; {
		page, err := operator.List(ctx, socket, after)
		if err != nil {
			return "", err
		}
		if page.Scope != report.Scope || page.EpochID != m.EpochID {
			return "", hold
		}
		for _, item := range page.Items {
			if item.SubmissionID != m.SubmissionID {
				continue
			}
			if item.TaskID != report.TaskID || item.Run != report.Run || item.RequestSHA256 != report.RequestSHA256 ||
				item.CandidateRevision != report.CandidateRevision || item.EvidenceSHA256 != evidence ||
				item.DeliveryStage != report.Stage || item.BuildAttempt != report.Attempt || item.Verification != "failed" ||
				item.FurtherBuilds == nil || *item.FurtherBuilds != 1 || slices.Contains(item.PermittedNextActions, contracts.DeliveryApprove) ||
				item.State != "waiting-for-review" || item.Deadline == nil || !time.Now().Before(*item.Deadline) ||
				!slices.Contains(item.PermittedNextActions, contracts.DeliveryRepair) {
				return "", hold
			}
			return evidence, nil
		}
		if page.NextAfter == "" || page.NextAfter >= m.SubmissionID {
			return "", hold
		}
		after = page.NextAfter
	}
}

func writeDecisionDraft(ctx context.Context, socket string, m contracts.Manifest, path string, report taskReviewSummary) error {
	evidence, err := decisionDraftEvidence(ctx, socket, m, report)
	if err != nil {
		return err
	}
	// Explicitly include the empty findings field. The normal wire contract
	// omits empty findings, which would hide an input the reviewer must supply.
	draft := struct {
		Decision contracts.DeliveryDecision `json:"decision"`
		Findings string                     `json:"findings"`
	}{Decision: contracts.DeliveryDecision{
		Run: report.Run, RequestSHA256: report.RequestSHA256, Candidate: report.CandidateRevision, EvidenceSHA256: evidence,
	}}
	invalid := contracts.Reject(contracts.CodeInvalid, "use a new absolute decision draft path in an owner-only directory (0700)")
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path {
		return invalid
	}
	dir := filepath.Dir(path)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return invalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return invalid
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) || opened.Mode().Perm() != 0700 {
		return invalid
	}
	stat, ok := opened.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return invalid
	}
	file, err := root.OpenFile(filepath.Base(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return invalid
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	writeErr := encoder.Encode(draft)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return contracts.Reject(contracts.CodeInvalid, "decision draft write failed; discard any incomplete file")
	}
	return nil
}
