package contracts

import (
	"errors"
	"strings"
	"time"
)

// ErrDeliveryHandoffComplete identifies a verified terminal decision conflict.
var ErrDeliveryHandoffComplete = errors.New("delivery handoff is already complete")

const (
	DeliveryAttemptID   = "delivery-1"
	DeliveryWaitingPlan = "WAITING_PLAN"
	DeliveryBuild       = "build"
	DeliveryCommit      = "commit"
	DeliveryVerify      = "verify"
	DeliveryReview      = "review-input"
	DeliveryHandoff     = "handoff"

	DeliveryStart     = "start"
	DeliveryCheckPlan = "check-plan"
	DeliveryObserve   = "observe"
	DeliveryCancel    = "cancel"
	DeliveryReconcile = "reconcile"

	DeliveryAccepted = "accepted"
	DeliveryRejected = "rejected"
	DeliveryPending  = "pending"
	DeliveryStopped  = "stopped"

	DeliveryApprove = "approve"
	DeliveryRepair  = "request-changes"

	DeliveryWindow      = 30 * time.Minute
	DeliveryStageWindow = 3 * time.Minute
)

type DeliveryTarget struct {
	RepairGrant      DraftRepairGrant `json:"repair_grant,omitzero"`
	ConfigSHA256     string           `json:"config_sha256"`
	File             string           `json:"file,omitempty"`
	TaskSHA256       string           `json:"task_sha256,omitempty"`
	FundedPublicTask bool             `json:"funded_public_task,omitempty"`
}

// DeliveryCall records one immutable stage before it can have effects.
// Activities read private artifacts by scoped identity and verify their digests.
type DeliveryCall struct {
	Scope          Scope                 `json:"scope"`
	Run            RunRef                `json:"run"`
	RequestSHA256  string                `json:"request_sha256"`
	ConfigSHA256   string                `json:"config_sha256"`
	BaseRevision   string                `json:"base_revision"`
	File           string                `json:"file,omitempty"`
	TaskSHA256     string                `json:"task_sha256,omitempty"`
	Stage          string                `json:"stage"`
	Attempt        int                   `json:"attempt"`
	IssuedAt       time.Time             `json:"issued_at"`
	Deadline       time.Time             `json:"deadline"`
	Predecessor    string                `json:"predecessor_sha256,omitempty"`
	Candidate      string                `json:"candidate_revision,omitempty"`
	Decision       *DeliveryDecision     `json:"decision,omitempty"`
	RepairReason   string                `json:"repair_reason,omitempty"`
	DraftRepair    *DraftRepair          `json:"draft_repair,omitempty"`
	ServiceHandoff *LocalHandoffDecision `json:"service_handoff,omitempty"`
}

type DeliveryControl struct {
	RequestSHA256 string `json:"request_sha256"`
	Action        string `json:"action"`
}

type DeliveryStep struct {
	Call       DeliveryCall `json:"call"`
	Action     string       `json:"action"`
	PlanSHA256 string       `json:"plan_sha256,omitempty"`
}

type DeliveryStageResult struct {
	FailureReason  string               `json:"failure_reason,omitempty"`
	CallSHA256     string               `json:"call_sha256"`
	Outcome        string               `json:"outcome"`
	EvidenceSHA256 string               `json:"evidence_sha256,omitempty"`
	Candidate      string               `json:"candidate_revision,omitempty"`
	Review         *DeliveryReviewInput `json:"review_input,omitempty"`
	Artifact       *Artifact            `json:"artifact,omitempty"`
}

// DeliveryReviewInput is the exact source and behavior evidence a reviewer
// receives. It carries no substantive code-review verdict.
type DeliveryReviewInput struct {
	BaseRevision       string   `json:"base_revision"`
	CandidateRevision  string   `json:"candidate_revision"`
	ParentRevision     string   `json:"parent_revision,omitempty"`
	Tree               string   `json:"tree_object_id"`
	File               string   `json:"file"`
	BlobSHA256         string   `json:"blob_sha256"`
	ProposalSHA256     string   `json:"proposal_sha256"`
	VerificationSHA256 string   `json:"verification_sha256"`
	ObservedSHA256     string   `json:"observed_sha256"`
	Bundle             Artifact `json:"bundle"`
}

// DeliveryDecision enters through operator authority, outside candidate execution.
type DeliveryDecision struct {
	ID             string `json:"decision_id"`
	Action         string `json:"action"`
	Run            RunRef `json:"run"`
	RequestSHA256  string `json:"request_sha256"`
	Candidate      string `json:"candidate_revision"`
	EvidenceSHA256 string `json:"evidence_sha256"`
	FindingsSHA256 string `json:"findings_sha256,omitempty"`
}

type DeliveryResult struct {
	Progress DeliveryProgress `json:"progress"`
	Evidence *Artifact        `json:"evidence,omitempty"`
}

type DeliveryProgress struct {
	CancellationRequested bool                   `json:"cancellation_requested,omitempty"`
	Call                  DeliveryCall           `json:"call"`
	State                 string                 `json:"state"`
	Receipt               *DeliveryStageResult   `json:"receipt,omitempty"`
	Question              *ClarificationQuestion `json:"clarification_question,omitempty"`
	QuestionSHA256        string                 `json:"clarification_question_sha256,omitempty"`
	Clarifications        []ClarificationReceipt `json:"clarifications,omitempty"`
}

// ApprovedFile resolves the persisted legacy clamp selection and the explicit
// file selected by newer single-file task enrollments.
func (c DeliveryCall) ApprovedFile() string {
	if c.File == "" {
		return CheckFixturePath
	}
	return c.File
}

func validDeliveryTask(file, digest string) bool {
	return file == "" && digest == "" || ValidProposalPath(file) && IsDigest(digest)
}

func ExpectedDeliveryTaskQueue(evidenceRoot string, scope Scope, target DeliveryTarget) string {
	digest, _ := Digest(struct {
		Root   string
		Scope  Scope
		Target DeliveryTarget
	}{evidenceRoot, scope, target})
	return "factory-delivery-v1-" + digest
}

func (d DeliveryDecision) Validate() error {
	if !slug.MatchString(d.ID) || (d.Action != DeliveryApprove && d.Action != DeliveryRepair) ||
		!opaque(d.Run.WorkflowID, 256) || !opaque(d.Run.RunID, 256) || !IsDigest(d.RequestSHA256) ||
		!opaque(d.Candidate, 256) || !IsDigest(d.EvidenceSHA256) ||
		(d.Action == DeliveryApprove || d.FindingsSHA256 != "") && !IsDigest(d.FindingsSHA256) {
		return Reject(CodeInvalid, "invalid delivery decision")
	}
	return nil
}

func (c DeliveryCall) Validate() error {
	if c.Scope.Validate() != nil || !opaque(c.Run.WorkflowID, 256) || !opaque(c.Run.RunID, 256) ||
		!IsDigest(c.RequestSHA256) || !IsDigest(c.ConfigSHA256) || !opaque(c.BaseRevision, 256) ||
		!validDeliveryTask(c.File, c.TaskSHA256) ||
		c.Attempt < 1 || c.Attempt > 2 || !canonicalTime(c.IssuedAt) || !canonicalTime(c.Deadline) ||
		!c.IssuedAt.Before(c.Deadline) || c.Deadline.Sub(c.IssuedAt) > DeliveryStageWindow ||
		(c.Predecessor != "" && !IsDigest(c.Predecessor)) {
		return Reject(CodeInvalid, "invalid scoped delivery stage")
	}
	genericRepair := c.TaskSHA256 != "" && c.Stage == DeliveryBuild && c.Attempt == 2
	if genericRepair && !validRepairReason(c.RepairReason) || !genericRepair && c.RepairReason != "" {
		return Reject(CodeInvalid, "only the scheduled public task repair carries a closed reason")
	}
	if c.DraftRepair != nil {
		repair := c.DraftRepair
		if repair.Validate() != nil || c.TaskSHA256 == "" || c.Attempt != 2 ||
			c.Run.WorkflowID != repair.WorkflowID() || c.RequestSHA256 != repair.OriginalRequestSHA256 ||
			c.BaseRevision != repair.OriginalReview.BaseRevision || c.File != repair.OriginalReview.File ||
			c.IssuedAt.Before(repair.AuthorizedAt) {
			return Reject(CodeConflict, "delivery stage differs from its admitted draft repair")
		}
	} else if c.RepairReason == RepairDraftFeedback {
		return Reject(CodeConflict, "draft feedback requires the admitted owner correction")
	}
	if c.ServiceHandoff != nil && !c.matchesServiceHandoff() {
		return Reject(CodeConflict, "service handoff differs from its scheduled stage")
	}
	if c.Decision != nil && (c.Decision.Validate() != nil || c.Decision.Run != c.Run ||
		c.Decision.RequestSHA256 != c.RequestSHA256 || c.Decision.Candidate != c.Candidate ||
		c.Decision.EvidenceSHA256 != c.Predecessor) {
		return Reject(CodeConflict, "delivery decision differs from the scheduled stage")
	}
	switch c.Stage {
	case DeliveryBuild:
		if c.DraftRepair != nil {
			digest, _ := Digest(c.DraftRepair.OriginalReview)
			if c.Candidate == c.DraftRepair.OriginalReview.CandidateRevision && c.Predecessor == digest &&
				c.Decision == nil && c.RepairReason == RepairDraftFeedback {
				return nil
			}
			break
		}
		if c.Attempt == 1 && c.Candidate == "" && c.Predecessor == "" && c.Decision == nil ||
			c.Attempt == 2 && c.Decision != nil && c.Decision.Action == DeliveryRepair {
			return nil
		}
	case DeliveryCommit:
		if c.Candidate == "" && c.Decision == nil && IsDigest(c.Predecessor) {
			return nil
		}
	case DeliveryVerify, DeliveryReview:
		if opaque(c.Candidate, 256) && c.Decision == nil && IsDigest(c.Predecessor) {
			return nil
		}
	case DeliveryHandoff:
		if c.ServiceHandoff != nil || c.Decision != nil && c.Decision.Action == DeliveryApprove {
			return nil
		}
	}
	return Reject(CodeConflict, "delivery stage lacks the required predecessor or authority")
}

// CheckVerificationRejection binds an evidence lookup to the current verifier
// stage. The result alone does not establish whether the verifier launched.
func (a Admission) CheckVerificationRejection(evidence string) error {
	d := a.Delivery
	if d == nil || d.State != a.State || d.Call.Scope != a.Scope || d.Call.Run != a.Run ||
		d.Call.RequestSHA256 != a.RequestDigest || d.Call.Stage != DeliveryVerify || d.Receipt == nil ||
		(d.Receipt.Outcome != DeliveryRejected && d.Receipt.Outcome != DeliveryStopped) ||
		d.Receipt.EvidenceSHA256 != evidence || !IsDigest(evidence) {
		return Reject(CodeConflict, "evidence differs from the current rejected verifier stage")
	}
	return d.Call.CheckResult(*d.Receipt)
}

func (c DeliveryCall) CheckResult(r DeliveryStageResult) error {
	digest, _ := Digest(c)
	if r.CallSHA256 != digest {
		return Reject(CodeConflict, "delivery result differs from the scheduled stage")
	}
	if r.FailureReason != "" && (r.FailureReason != PythonStdoutLimit || c.Stage != DeliveryVerify ||
		c.File == "" || r.Outcome != DeliveryRejected) {
		return Reject(CodeConflict, "the stdout limit reason requires a rejected public-file verification")
	}
	if r.Outcome == DeliveryPending {
		if r.Candidate == "" && r.Artifact == nil && r.Review == nil && r.EvidenceSHA256 == "" {
			return nil
		}
	}
	if (r.Outcome == DeliveryAccepted || r.Outcome == DeliveryRejected || r.Outcome == DeliveryStopped) && IsDigest(r.EvidenceSHA256) {
		validCandidate := r.Candidate == c.Candidate
		if c.Stage == DeliveryBuild {
			validCandidate = r.Candidate == ""
		} else if c.Stage == DeliveryCommit && r.Outcome == DeliveryAccepted {
			validCandidate = opaque(r.Candidate, 256) && r.Candidate != c.BaseRevision
			if c.DraftRepair != nil {
				validCandidate = validCandidate && r.Candidate != c.DraftRepair.OriginalReview.CandidateRevision
			}
		}
		if !validCandidate {
			return Reject(CodeConflict, "delivery result differs from its candidate")
		}
		if (c.Stage == DeliveryReview || c.Stage == DeliveryHandoff) && r.Outcome == DeliveryAccepted {
			view := r.Review
			var parent string
			if c.DraftRepair != nil {
				parent = c.DraftRepair.OriginalReview.CandidateRevision
			}
			if view != nil && view.ParentRevision == parent && view.BaseRevision == c.BaseRevision && view.CandidateRevision == c.Candidate &&
				opaque(view.Tree, 256) && view.File == c.ApprovedFile() && IsDigest(view.BlobSHA256) &&
				IsDigest(view.ProposalSHA256) && IsDigest(view.VerificationSHA256) && IsDigest(view.ObservedSHA256) &&
				validDeliveryArtifact(view.Bundle) {
				viewDigest, _ := Digest(view)
				if viewDigest == r.EvidenceSHA256 && (c.Stage == DeliveryReview && r.Artifact == nil && view.VerificationSHA256 == c.Predecessor ||
					c.Stage == DeliveryHandoff && r.Artifact != nil && *r.Artifact == view.Bundle &&
						viewDigest == c.Predecessor && (c.ServiceHandoff == nil || c.ServiceHandoff.Statement.BundleSHA256 == view.Bundle.SHA256)) {
					return nil
				}
			}
		} else if r.Artifact == nil && r.Review == nil {
			return nil
		}
	}
	return Reject(CodeConflict, "delivery stage result lacks exact terminal evidence")
}

func validDeliveryArtifact(a Artifact) bool {
	if a.Size <= 0 || !IsDigest(a.SHA256) {
		return false
	}
	for _, part := range strings.Split(a.RelativePath, "/") {
		if !opaque(part, 256) || part == "." || part == ".." || strings.Contains(part, "\\") {
			return false
		}
	}
	return len(a.RelativePath) <= 4096
}

func (p DeliveryProgress) Validate(in FixtureInput, run RunRef) error {
	c := p.Call
	if in.Enrollment.Delivery == nil || c.Validate() != nil ||
		(in.Enrollment.Delivery.FundedPublicTask && c.Attempt != 1) ||
		c.Scope != in.Manifest.Scope || c.Run != run || c.RequestSHA256 != in.RequestDigest ||
		c.ConfigSHA256 != in.Enrollment.Delivery.ConfigSHA256 || c.BaseRevision != in.Manifest.BaseRevision ||
		c.File != in.Enrollment.Delivery.File || c.TaskSHA256 != in.Enrollment.Delivery.TaskSHA256 {
		return Reject(CodeConflict, "delivery progress does not match the admitted run")
	}
	if (c.DraftRepair == nil) != (in.DraftRepair == nil) ||
		c.DraftRepair != nil && (*c.DraftRepair != *in.DraftRepair || in.DraftRepair.ValidateInput(in.Enrollment, in.Manifest, in.RequestDigest) != nil) {
		return Reject(CodeConflict, "delivery progress differs from its admitted draft repair")
	}
	if c.ServiceHandoff != nil {
		if err := c.ServiceHandoff.verifyHistory(in); err != nil {
			return err
		}
	}
	if p.Receipt != nil {
		if err := c.CheckResult(*p.Receipt); err != nil {
			return err
		}
	}
	if err := p.validateClarifications(in); err != nil {
		return err
	}
	switch p.State {
	case DeliveryWaitingPlan:
		if c.Stage == DeliveryBuild && c.TaskSHA256 != "" && p.Receipt == nil && !p.CancellationRequested {
			return nil
		}
	case "WAITING_CLARIFICATION":
		return nil
	case "RUNNING", "UNKNOWN", "CANCEL_REQUESTED":
		return nil
	case "WAITING_DECISION":
		if p.Receipt != nil && (c.Stage == DeliveryReview && p.Receipt.Outcome == DeliveryAccepted ||
			(c.Stage == DeliveryReview || c.Stage == DeliveryVerify) && p.Receipt.Outcome == DeliveryRejected) {
			return nil
		}
	case "FINALIZING", "SUCCEEDED":
		if c.Stage == DeliveryHandoff && p.Receipt != nil && p.Receipt.Outcome == DeliveryAccepted {
			return nil
		}
	case "FAILED", "STOPPED":
		if p.Receipt != nil && p.Receipt.Outcome != DeliveryPending {
			return nil
		}
	}
	return Reject(CodeConflict, "delivery progress lacks the required stage evidence")
}

func (p DeliveryProgress) validateClarifications(in FixtureInput) error {
	c := p.Call
	if !in.Manifest.RequireClarification && (p.Question != nil || len(p.Clarifications) != 0) || len(p.Clarifications) > c.Attempt {
		return Reject(CodeConflict, "delivery has unexpected clarification evidence")
	}
	binds := func(q ClarificationQuestion) bool {
		return q.Validate() == nil && q.Run == c.Run && q.RequestSHA256 == c.RequestSHA256 &&
			q.ConfigSHA256 == c.ConfigSHA256 && !q.ExpiresAt.After(in.Enrollment.ExpiresAt)
	}
	lastAttempt := 0
	seen := map[string]bool{}
	for _, r := range p.Clarifications {
		if r.Validate() != nil || !binds(r.Question) || r.Question.Attempt <= lastAttempt ||
			r.Question.Attempt > c.Attempt || seen[r.Reply.ID] {
			return Reject(CodeConflict, "delivery has mismatched clarification evidence")
		}
		seen[r.Reply.ID], lastAttempt = true, r.Question.Attempt
	}
	if p.Question != nil {
		q := *p.Question
		hash, _ := Digest(q)
		if hash != p.QuestionSHA256 || !binds(q) || q.Attempt != c.Attempt || q.Attempt <= lastAttempt || c.Stage != DeliveryReview || c.Candidate != q.Candidate ||
			p.Receipt == nil || p.Receipt.Outcome != DeliveryAccepted || p.Receipt.EvidenceSHA256 != q.ReviewSHA256 ||
			p.State != "WAITING_CLARIFICATION" && p.State != "CANCEL_REQUESTED" {
			return Reject(CodeConflict, "clarification question differs from the pending review")
		}
	} else if p.State == "WAITING_CLARIFICATION" || p.QuestionSHA256 != "" {
		return Reject(CodeConflict, "delivery has no pending clarification question")
	}
	approvedReview := c.Stage == DeliveryReview && p.State == "WAITING_DECISION" && p.Receipt != nil && p.Receipt.Outcome == DeliveryAccepted
	if in.Manifest.RequireClarification && (c.Stage == DeliveryHandoff || approvedReview) {
		if lastAttempt != c.Attempt {
			return Reject(CodeConflict, "handoff has no accepted clarification for this candidate")
		}
		q := p.Clarifications[len(p.Clarifications)-1].Question
		reviewDigest := c.Predecessor
		if approvedReview {
			reviewDigest = p.Receipt.EvidenceSHA256
		}
		if q.Candidate != c.Candidate || q.ReviewSHA256 != reviewDigest {
			return Reject(CodeConflict, "handoff clarification differs from the approved candidate")
		}
	}
	return nil
}

// DeliveryLaunchRef supplies the same attempt identity to delivery and operator readback.
func DeliveryLaunchRef(scope Scope, run RunRef, stage string, attemptNumber int, publicTask bool) LaunchRef {
	attempt := "one"
	if attemptNumber == 2 {
		stage += "-repair"
		attempt = "two"
	}
	launch := "clamp"
	if publicTask {
		launch = "public-file"
	}
	return LaunchRef{Scope: scope, Run: run, StepID: stage, AttemptID: attempt, LaunchID: launch}
}
