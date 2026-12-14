package reviewevidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

type PullIdentity = contracts.ReviewPullIdentity

type ReviewDisposition struct {
	Outcome     string `json:"outcome"`
	NotesSHA256 string `json:"notes_sha256"`
}

// AcceptanceReview binds a separate read-only reviewer session to the
// owner's decision. The signed notes identify the evaluated criteria.
type AcceptanceReview struct {
	Version          string            `json:"version"`
	ProvenanceSHA256 string            `json:"provenance_sha256"`
	CompletionSHA256 string            `json:"completion_sha256"`
	CriteriaSHA256   string            `json:"criteria_sha256"`
	Disposition      ReviewDisposition `json:"disposition"`
}

type DispositionInput struct {
	Acceptance *AcceptanceReview `json:"acceptance,omitempty"`
	Pull       PullIdentity      `json:"pull"`
	Code       struct {
		Version          string            `json:"version"`
		ProvenanceSHA256 string            `json:"provenance_sha256"`
		CompletionSHA256 string            `json:"completion_sha256"`
		Disposition      ReviewDisposition `json:"disposition"`
	} `json:"code"`
	Security struct {
		Version        string                    `json:"version"`
		ManifestSHA256 string                    `json:"manifest_sha256"`
		Hosted         *contracts.HostedSecurity `json:"hosted,omitempty"`
		Disposition    ReviewDisposition         `json:"disposition"`
	} `json:"security"`
}

type LocalReviewTarget struct {
	AcceptanceDirectory string
	RequireAcceptance   bool
	Pull                PullIdentity
	Repository          contracts.PublicGitHubRepository
	Settings            string
	Authority           contracts.LocalReviewAuthority
	CodeDirectory       string
	SecurityDirectory   string
	Hosted              *contracts.HostedSecurity
}

type LocalReviewStatement struct {
	SchemaVersion  int                              `json:"schema_version"`
	Purpose        string                           `json:"purpose"`
	Repository     contracts.PublicGitHubRepository `json:"repository"`
	Settings       string                           `json:"settings_revision"`
	Principal      string                           `json:"principal"`
	ReviewedAt     time.Time                        `json:"reviewed_at"`
	Input          DispositionInput                 `json:"input"`
	CodeSHA256     string                           `json:"code_evidence_sha256"`
	SecuritySHA256 string                           `json:"security_evidence_sha256"`
}

type VerifiedLocalReview struct {
	Statement LocalReviewStatement      `json:"statement"`
	State     string                    `json:"state"`
	Code      CodeEvidence              `json:"code"`
	Security  *SecurityEvidence         `json:"security,omitempty"`
	Hosted    *contracts.HostedSecurity `json:"hosted,omitempty"`
	Raw       []byte                    `json:"-"`
	Signature []byte                    `json:"-"`
}

const dispositionPurpose = "nwaf-local-review-disposition"

func (d ReviewDisposition) valid() bool {
	return contracts.IsDigest(d.NotesSHA256) && (d.Outcome == "accepted" || d.Outcome == "changes_required")
}

func (t LocalReviewTarget) valid() bool {
	return t.Pull.Validate() == nil && t.Repository.Validate() == nil && contracts.IsDigest(t.Settings) && t.Authority.Validate() == nil
}

func PrepareDisposition(target LocalReviewTarget, input DispositionInput, now time.Time) (LocalReviewStatement, error) {
	var out LocalReviewStatement
	if !target.valid() || input.Pull != target.Pull || now.IsZero() ||
		!input.Code.Disposition.valid() || !input.Security.Disposition.valid() {
		return out, contracts.Reject(contracts.CodeInvalid, "disposition requires exact PR pins and separate decisions with private notes digests")
	}
	evidence, err := inspectDisposition(target, input)
	if err != nil {
		return out, err
	}
	if evidence.completedAt().After(now) {
		return out, contracts.Reject(contracts.CodeConflict, "security review completed after the operator disposition")
	}
	code, security, err := dispositionEvidenceDigests(evidence)
	if err != nil {
		return out, err
	}
	return LocalReviewStatement{SchemaVersion: contracts.Version, Purpose: dispositionPurpose,
		Repository: target.Repository, Settings: target.Settings, Principal: target.Authority.Principal,
		ReviewedAt: now.UTC(), Input: input, CodeSHA256: code, SecuritySHA256: security}, nil
}

// VerifyDisposition requires a detached signature from the public key pinned
// in the repository policy and rechecks both private captures.
func VerifyDisposition(target LocalReviewTarget, directory string, now time.Time) (VerifiedLocalReview, error) {
	var out VerifiedLocalReview
	if !target.valid() || now.IsZero() {
		return out, contracts.Reject(contracts.CodeInvalid, "verification requires an exact PR and configured local review authority")
	}
	root, err := openArtifactRoot(directory)
	if err != nil {
		return out, err
	}
	defer root.Close()
	raw, err := readArtifact(root, "disposition.json")
	if err != nil {
		return out, err
	}
	signature, err := readArtifact(root, "disposition.sig")
	if err != nil {
		return out, err
	}
	statement, err := ReadSignedStatement(target.Authority, raw, signature, now)
	if err != nil {
		return out, err
	}
	if statement.Input.Pull != target.Pull || statement.Repository != target.Repository || statement.Settings != target.Settings {
		return out, contracts.Reject(contracts.CodeConflict, "signed disposition differs from the exact repository, PR or settings")
	}
	out, err = inspectDisposition(target, statement.Input)
	if err != nil {
		return VerifiedLocalReview{}, err
	}
	code, security, err := dispositionEvidenceDigests(out)
	if err != nil || code != statement.CodeSHA256 || security != statement.SecuritySHA256 ||
		out.completedAt().After(statement.ReviewedAt) {
		return VerifiedLocalReview{}, contracts.Reject(contracts.CodeConflict, "review evidence differs from signed disposition")
	}
	out.Statement, out.State, out.Raw, out.Signature = statement, "hold", raw, signature
	if statement.Input.Code.Disposition.Outcome == "accepted" && statement.Input.Security.Disposition.Outcome == "accepted" {
		out.State = "both_reviews_accepted"
	}
	return out, nil
}

// ReadSignedStatement verifies the signed claim. Callers verifying current
// evidence must also open and recheck both private artifact sets.
func ReadSignedStatement(authority contracts.LocalReviewAuthority, raw, signature []byte, now time.Time) (LocalReviewStatement, error) {
	var statement LocalReviewStatement
	if authority.Validate() != nil || now.IsZero() || len(raw) > jsoninput.MaxBytes {
		return statement, contracts.Reject(contracts.CodeInvalid, "disposition requires a configured local review authority")
	}
	key, _ := base64.StdEncoding.Strict().DecodeString(authority.PublicKey)
	if !ed25519.Verify(key, raw, signature) {
		return statement, contracts.Reject(contracts.CodeConflict, "disposition lacks the configured operator's signature")
	}
	if jsoninput.Decode(raw, &statement) != nil || statement.SchemaVersion != contracts.Version ||
		statement.Purpose != dispositionPurpose || statement.Input.Pull.Validate() != nil || statement.Repository.Validate() != nil ||
		!contracts.IsDigest(statement.Settings) || !contracts.IsDigest(statement.CodeSHA256) ||
		!contracts.IsDigest(statement.SecuritySHA256) || statement.Principal != authority.Principal ||
		statement.ReviewedAt.IsZero() || statement.ReviewedAt.After(now) ||
		!statement.Input.Code.Disposition.valid() || !statement.Input.Security.Disposition.valid() {
		return LocalReviewStatement{}, contracts.Reject(contracts.CodeConflict, "signed disposition contains an invalid reviewer or decision")
	}
	return statement, nil
}

func inspectDisposition(target LocalReviewTarget, input DispositionInput) (VerifiedLocalReview, error) {
	code, err := InspectCode(CodeTarget{Directory: target.CodeDirectory, Base: target.Pull.Base, Head: target.Pull.Head,
		Version: input.Code.Version, ProvenanceSHA256: input.Code.ProvenanceSHA256, CompletionSHA256: input.Code.CompletionSHA256})
	if err != nil {
		return VerifiedLocalReview{}, err
	}
	if err := verifyAcceptance(target, input.Acceptance, code); err != nil {
		return VerifiedLocalReview{}, err
	}
	if h := target.Hosted; h != nil {
		if target.SecurityDirectory != "" || input.Security.Hosted == nil || *input.Security.Hosted != *h ||
			input.Security.ManifestSHA256 != "" || input.Security.Version != "codex-connector-v1" ||
			h.Pull != target.Pull || h.Repository != target.Repository || h.Outcome != "no_issues_reported" ||
			h.CompletedAt.IsZero() || !contracts.IsDigest(h.ReceiptDigest) || !contracts.IsDigest(h.SummaryDigest) {
			return VerifiedLocalReview{}, contracts.Reject(contracts.CodeConflict, "hosted evidence differs from live readback")
		}
		return VerifiedLocalReview{Code: code, Hosted: h}, nil
	}
	if input.Security.Hosted != nil || input.Security.Version == "codex-connector-v1" {
		return VerifiedLocalReview{}, contracts.Reject(contracts.CodeConflict, "hosted disposition requires fresh GitHub readback")
	}
	security, err := InspectSecurity(SecurityTarget{Directory: target.SecurityDirectory, Base: target.Pull.Base, Head: target.Pull.Head,
		Producer: input.Security.Version, ManifestSHA256: input.Security.ManifestSHA256})
	if err != nil {
		return VerifiedLocalReview{}, err
	}
	return VerifiedLocalReview{Code: code, Security: &security}, nil
}

func (out VerifiedLocalReview) completedAt() time.Time {
	if out.Hosted != nil {
		return out.Hosted.CompletedAt
	}
	return out.Security.CompletedAt
}

func dispositionEvidenceDigests(out VerifiedLocalReview) (string, string, error) {
	code, err := contracts.Digest(out.Code)
	if err != nil {
		return "", "", err
	}
	if out.Hosted != nil {
		security, err := contracts.Digest(out.Hosted)
		return code, security, err
	}
	security, err := contracts.Digest(*out.Security)
	return code, security, err
}

func verifyAcceptance(target LocalReviewTarget, a *AcceptanceReview, code CodeEvidence) error {
	if !target.RequireAcceptance {
		if a != nil || target.AcceptanceDirectory != "" {
			return contracts.Reject(contracts.CodeInvalid, "unexpected acceptance review for this route")
		}
		return nil
	}
	if a == nil || target.AcceptanceDirectory == "" || !contracts.IsDigest(a.CriteriaSHA256) || !a.Disposition.valid() || a.Disposition.Outcome != "accepted" {
		return contracts.Reject(contracts.CodeConflict, "maintainer PR requires an accepted independent review of the criteria")
	}
	extra, err := InspectCode(CodeTarget{Directory: target.AcceptanceDirectory, Base: target.Pull.Base, Head: target.Pull.Head, Version: a.Version, ProvenanceSHA256: a.ProvenanceSHA256, CompletionSHA256: a.CompletionSHA256})
	if err != nil {
		return err
	}
	if extra.SessionID == code.SessionID || extra.LogSHA256 == code.LogSHA256 {
		return contracts.Reject(contracts.CodeConflict, "acceptance requires a separate reviewer session")
	}
	root, err := openArtifactRoot(target.AcceptanceDirectory)
	if err != nil {
		return err
	}
	defer root.Close()
	criteria, err := readArtifact(root, "criteria.txt")
	if err != nil || len(bytes.TrimSpace(criteria)) == 0 || contracts.SHA256(criteria) != a.CriteriaSHA256 {
		return contracts.Reject(contracts.CodeConflict, "acceptance criteria differ from the signed decision")
	}
	log, err := readArtifact(root, "review.log")
	_, prompt, ok := bytes.Cut(log, []byte("\nuser\n"))
	if err != nil || !ok || contracts.SHA256(log) != extra.LogSHA256 || !bytes.HasPrefix(prompt, append(bytes.Clone(criteria), '\n')) {
		return contracts.Reject(contracts.CodeConflict, "acceptance prompt must begin with the reviewed criteria")
	}
	return nil
}
