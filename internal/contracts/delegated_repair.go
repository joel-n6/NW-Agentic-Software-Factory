package contracts

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

// DraftRepairGrant belongs to the reviewed delivery configuration. Its zero
// value preserves existing enrollment digests and never delegates a repair.
// The manifest pins the scope, submission, base and task. The enclosing
// enrollment pins the workers, file, policy inputs and expiry.
type DraftRepairGrant struct {
	Version          int                    `json:"version"`
	ManifestSHA256   string                 `json:"manifest_sha256"`
	Repository       PublicGitHubRepository `json:"repository"`
	Issue            uint64                 `json:"issue,string"`
	CriteriaSHA256   string                 `json:"criteria_sha256"`
	SettingsRevision string                 `json:"settings_revision"`
	CorrectionSHA256 string                 `json:"correction_sha256"`
	Check            ReviewCheck            `json:"check"`
	Attempts         int                    `json:"attempts"`
	Service          LocalReviewAuthority   `json:"service"`
}

func (g DraftRepairGrant) Validate() error {
	name := g.Check.Name
	if g.Version != 1 || g.Attempts != 2 || g.Repository.Validate() != nil || g.Issue == 0 ||
		!IsDigest(g.ManifestSHA256) || !IsDigest(g.CriteriaSHA256) || !IsDigest(g.SettingsRevision) ||
		!IsDigest(g.CorrectionSHA256) || g.Service.Validate() != nil || g.Check.AppID == 0 ||
		name == "" || len(name) > 128 || strings.TrimSpace(name) != name || strings.ContainsFunc(name, unicode.IsControl) ||
		name == "Codex code review" || name == "Codex Security" || name == SoloCheckName {
		return Reject(CodeInvalid, "repair grant requires one pinned issue, correction, service and CI producer under the two-build limit")
	}
	return nil
}

// DraftRepairServiceDecision is distinct from owner approval. The service
// signs only after the independent read and policy checks. No branch update,
// provider call or acceptance review is authorized by this signature.
type DraftRepairServiceDecision struct {
	Principal        string      `json:"principal"`
	Check            ReviewCheck `json:"check"`
	SettingsRevision string      `json:"settings_revision"`
	Signature        string      `json:"signature"`
}

// ServiceSigningBytes binds the entire immutable handoff, observation and
// dispatch window to this enrollment. No private key enters workflow history.
func (d DraftRepair) ServiceSigningBytes(e Enrollment) ([]byte, error) {
	if e.Delivery == nil || e.Delivery.FundedPublicTask || e.Delivery.TaskSHA256 == "" {
		return nil, Reject(CodeConflict, "delegated repair requires an eligible delivery")
	}
	g := e.Delivery.RepairGrant
	if g.Validate() != nil || d.OwnerUID != 0 || d.Service.Principal != g.Service.Principal ||
		d.Service.SettingsRevision != g.SettingsRevision || d.Service.Check != g.Check ||
		d.OriginalRequestSHA256 != g.ManifestSHA256 || d.Feedback.Kind != DraftRepairCheckFailure ||
		d.Feedback.RepositoryID != fmt.Sprint(g.Repository.ID) || SHA256([]byte(d.Correction)) != g.CorrectionSHA256 {
		return nil, Reject(CodeConflict, "service decision differs from the enrolled repair grant")
	}
	pin, err := Digest(e)
	if err != nil {
		return nil, err
	}
	d.Service.Signature = ""
	return json.Marshal(struct {
		Purpose    string      `json:"purpose"`
		Enrollment string      `json:"enrollment_sha256"`
		Repair     DraftRepair `json:"repair"`
	}{"nwaf-draft-repair-v1", pin, d})
}

func (d DraftRepair) verifyService(e Enrollment, m Manifest) error {
	if err := m.Validate(e, d.AuthorizedAt); err != nil {
		return err
	}
	payload, err := d.ServiceSigningBytes(e)
	if err != nil {
		return err
	}
	digest, err := Digest(m)
	if err != nil || digest != d.OriginalRequestSHA256 {
		return Reject(CodeConflict, "repair was delegated for a different submission")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(e.Delivery.RepairGrant.Service.PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return Reject(CodeConflict, "invalid repair service key")
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(d.Service.Signature)
	if err != nil || base64.StdEncoding.EncodeToString(sig) != d.Service.Signature || !ed25519.Verify(key, payload, sig) {
		return Reject(CodeConflict, "repair service signature does not match the enrolled decision")
	}
	return nil
}
