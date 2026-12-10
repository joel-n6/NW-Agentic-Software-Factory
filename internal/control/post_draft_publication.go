package control

import (
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const draftApprovalMaxAge = 5 * time.Minute

// PublicationApproval binds one publication effect to an installed handoff.
type PublicationApproval struct {
	SchemaVersion            int                          `json:"schema_version"`
	Effect                   string                       `json:"effect,omitempty"`
	InstallationID           string                       `json:"installation_id"`
	NamespaceID              string                       `json:"namespace_id"`
	EnrollmentRun            contracts.RunRef             `json:"enrollment_run"`
	Run                      contracts.RunRef             `json:"run"`
	HandoffEvidenceSHA256    string                       `json:"handoff_evidence_sha256"`
	RepairCodeCheck          *github.RepairCodeCheck      `json:"repair_code_check,omitempty"`
	IntentSHA256             string                       `json:"intent_sha256"`
	AppInstallation          github.AppInstallationTarget `json:"app_installation"`
	ApprovedAt               time.Time                    `json:"approved_at"`
	ExpiresAt                time.Time                    `json:"expires_at"`
	EffectiveActionsReviewed bool                         `json:"effective_actions_reviewed"`
	NoPublisherBypass        bool                         `json:"no_publisher_bypass"`
	ExclusiveRefCustody      bool                         `json:"exclusive_ref_custody"`
}

func (a PublicationApproval) Authorizes(command string) bool {
	// Approvals issued before branch publication existed authorize a draft only.
	return command == "draft-create" && (a.Effect == "" || a.Effect == "draft") ||
		command == "branch-create" && a.Effect == "push"
}

func (a PublicationApproval) Validate(installationID string, e contracts.Enrollment, receipt contracts.EnrollmentReceipt,
	handoff contracts.Admission, intent github.DraftIntent) error {
	app := a.AppInstallation
	if a.SchemaVersion != contracts.Version || !a.EffectiveActionsReviewed || !a.NoPublisherBypass || !a.ExclusiveRefCustody ||
		!contracts.IsDigest(a.InstallationID) || !contracts.IsDigest(a.HandoffEvidenceSHA256) || !contracts.IsDigest(a.IntentSHA256) ||
		a.NamespaceID == "" || app.SchemaVersion != contracts.Version || app.AppID == 0 || app.InstallationID == 0 || app.AccountID == 0 ||
		a.ApprovedAt.IsZero() || a.ApprovedAt.Location() != time.UTC || a.ExpiresAt.Location() != time.UTC ||
		!a.ExpiresAt.After(a.ApprovedAt) || a.ExpiresAt.Sub(a.ApprovedAt) > draftApprovalMaxAge {
		return contracts.Reject(contracts.CodeInvalid, "draft requires a short owner approval confirming effective Actions policy, no bypass and custody of both refs")
	}
	if a.RepairCodeCheck != nil {
		if !a.Authorizes("draft-create") {
			return contracts.Reject(contracts.CodeConflict, "a behavioral check belongs to a draft approval")
		}
		if err := a.RepairCodeCheck.Validate(); err != nil {
			return err
		}
	}
	if intent.Target.Deadline.After(a.ExpiresAt) || !intent.Target.Deadline.After(a.ApprovedAt) {
		return contracts.Reject(contracts.CodeConflict, "draft target deadline differs from the approved dispatch window")
	}
	if err := ValidatePublicationHandoff(e, handoff, intent); err != nil {
		return err
	}
	if a.InstallationID != installationID || a.InstallationID != receipt.InstallationID || a.NamespaceID != receipt.NamespaceID ||
		a.EnrollmentRun != (contracts.RunRef{WorkflowID: receipt.WorkflowID, RunID: receipt.RunID}) ||
		a.Run != handoff.Run || a.HandoffEvidenceSHA256 != handoff.Artifact.SHA256 {
		return contracts.Reject(contracts.CodeConflict, "draft approval differs from the installed enrollment or verified handoff")
	}
	return nil
}

// ValidatePublicationHandoff binds a disposable intent to the downloaded
// handoff. The installed controller independently verifies retained history.
func ValidatePublicationHandoff(e contracts.Enrollment, handoff contracts.Admission, intent github.DraftIntent) error {
	if err := github.ValidateHandoffTarget(e, handoff, intent.Target); err != nil {
		return err
	}
	var parent string
	if handoff.DraftRepair != nil {
		parent = handoff.DraftRepair.OriginalReview.CandidateRevision
	}
	if intent.RepairParentSHA != parent {
		return contracts.Reject(contracts.CodeConflict, "publication intent differs from the verified draft repair parent")
	}
	return nil
}

func (a PublicationApproval) Current(now time.Time) bool {
	return !now.Before(a.ApprovedAt) && now.Before(a.ExpiresAt)
}
