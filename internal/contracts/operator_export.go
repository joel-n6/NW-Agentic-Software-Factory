package contracts

import "regexp"

// EvidenceExport is the bounded, redacted owner-socket view of one successful
// run. Use explicit fields so additions to private evidence stay private.
type EvidenceExport struct {
	SchemaVersion  int             `json:"schema_version"`
	Scope          Scope           `json:"scope"`
	Run            RunRef          `json:"run"`
	OriginalRun    *RunRef         `json:"original_run,omitempty"`
	Kind           string          `json:"kind"`
	State          string          `json:"state"`
	BaseRevision   string          `json:"base_revision"`
	EvidenceSHA256 string          `json:"evidence_sha256"`
	Delivery       *DeliveryExport `json:"delivery,omitempty"`
}

type DeliveryExport struct {
	CandidateRevision          string `json:"candidate_revision"`
	ParentRevision             string `json:"parent_revision,omitempty"`
	RecordedVerificationSHA256 string `json:"recorded_verification_sha256"`
	RecordedBundleSHA256       string `json:"recorded_bundle_sha256"`
	ServicePrincipal           string `json:"service_principal,omitempty"`
	SettingsRevision           string `json:"settings_revision,omitempty"`
}

var temporalRunID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var gitID = regexp.MustCompile(`^[0-9a-f]{1,256}$`)

// CheckFor protects both the projection and the CLI readback. The repository's
// pinned base determines the object ID format for its candidate.
func (e EvidenceExport) CheckFor(m Manifest, runID string) bool {
	if e.SchemaVersion != Version || e.Scope != m.Scope || e.Scope.Validate() != nil ||
		!m.CheckChildRun(e.Run, e.OriginalRun) || e.Run.RunID != runID ||
		e.State != "SUCCEEDED" || !IsDigest(e.EvidenceSHA256) ||
		e.BaseRevision != m.BaseRevision || !gitID.MatchString(e.BaseRevision) {
		return false
	}
	if m.DeliverCandidate {
		d := e.Delivery
		return e.Kind == "delivery" && d != nil && len(d.CandidateRevision) == len(e.BaseRevision) &&
			d.CandidateRevision != e.BaseRevision && gitID.MatchString(d.CandidateRevision) &&
			validDeliveryParent(e.BaseRevision, d.CandidateRevision, d.ParentRevision, e.OriginalRun) &&
			IsDigest(d.RecordedVerificationSHA256) && IsDigest(d.RecordedBundleSHA256) &&
			((d.ServicePrincipal == "" && d.SettingsRevision == "") ||
				(IsSlug(d.ServicePrincipal) && IsDigest(d.SettingsRevision)))
	}
	if m.ExecuteWorker {
		return e.Kind == "worker" && e.Delivery == nil
	}
	return e.Kind == "fixture" && e.Delivery == nil
}
