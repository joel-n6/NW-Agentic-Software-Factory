// Package contracts defines the versioned fixture data shared by the controller and worker.
package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	Version       = 1
	MaxAdmissions = 128
	MaxEpoch      = 24 * time.Hour
	MinRetention  = 72 * time.Hour
	MaxMessage    = 4096
	MaxDelay      = 60
)

const (
	CodeInvalid        = "invalid"
	CodeConflict       = "conflict"
	CodeCanceled       = "canceled"
	CodeExpired        = "expired"
	CodeHandoffDenied  = "service_handoff_denied"
	CodeMissingLineage = "missing_lineage"
	CodeUnknown        = "unknown"
	CodeEvidenceLost   = "evidence_lost"
	CodeCapacity       = "capacity"
)

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	cause   error
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }
func (e *Error) Unwrap() error { return e.cause }

func Reject(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// WithCause keeps diagnostic context without exposing it in the public message.
func WithCause(code, message string, cause error) *Error {
	return &Error{Code: code, Message: message, cause: cause}
}

type Scope struct {
	ProjectID    string `json:"project_id"`
	RepositoryID string `json:"repository_id"`
	SourceID     string `json:"source_id"`
}

type Enrollment struct {
	SchemaVersion   int             `json:"schema_version"`
	Scope           Scope           `json:"scope"`
	EpochID         string          `json:"epoch_id"`
	IssuedAt        time.Time       `json:"issued_at"`
	ExpiresAt       time.Time       `json:"expires_at"`
	RepositoryPath  string          `json:"repository_path"`
	BaseRevision    string          `json:"base_revision"`
	TemporalAddress string          `json:"temporal_address"`
	Namespace       string          `json:"namespace"`
	TaskQueue       string          `json:"task_queue"`
	EvidenceRoot    string          `json:"evidence_root"`
	Worker          *WorkerTarget   `json:"worker,omitempty"`
	Delivery        *DeliveryTarget `json:"delivery,omitempty"`
}

type Manifest struct {
	SchemaVersion        int       `json:"schema_version"`
	Scope                Scope     `json:"scope"`
	EpochID              string    `json:"epoch_id"`
	TaskID               string    `json:"task_id"`
	SubmissionID         string    `json:"submission_id"`
	IssuedAt             time.Time `json:"issued_at"`
	BaseRevision         string    `json:"base_revision"`
	Message              string    `json:"message"`
	SourceURI            string    `json:"source_uri,omitempty"`
	DelaySeconds         int       `json:"delay_seconds"`
	ExecuteWorker        bool      `json:"execute_worker,omitempty"`
	DeliverCandidate     bool      `json:"deliver_candidate,omitempty"`
	RequireClarification bool      `json:"require_clarification,omitempty"`
}

type EnrollmentReceipt struct {
	SchemaVersion    int    `json:"schema_version"`
	EnrollmentDigest string `json:"enrollment_digest"`
	NamespaceID      string `json:"namespace_id"`
	InstallationID   string `json:"installation_id,omitempty"`
	WorkflowID       string `json:"workflow_id"`
	RunID            string `json:"run_id,omitempty"`
	State            string `json:"state"`
}

type RunRef struct {
	WorkflowID string `json:"workflow_id"`
	RunID      string `json:"run_id"`
}

type Admission struct {
	SchemaVersion int               `json:"schema_version"`
	Scope         Scope             `json:"scope"`
	EpochID       string            `json:"epoch_id"`
	TaskID        string            `json:"task_id"`
	SubmissionID  string            `json:"submission_id"`
	RequestDigest string            `json:"request_digest"`
	AttemptID     string            `json:"attempt_id"`
	State         string            `json:"state"`
	Reason        string            `json:"reason,omitempty"`
	Run           RunRef            `json:"run"`
	Artifact      *Artifact         `json:"artifact,omitempty"`
	Process       *ProcessProgress  `json:"process,omitempty"`
	Delivery      *DeliveryProgress `json:"delivery,omitempty"`
	DraftRepair   *DraftRepair      `json:"draft_repair,omitempty"`
}

type Artifact struct {
	RelativePath string `json:"relative_path"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
}

type FixtureInput struct {
	Enrollment     Enrollment   `json:"enrollment"`
	Manifest       Manifest     `json:"manifest"`
	RequestDigest  string       `json:"request_digest"`
	Admission      *RunRef      `json:"admission,omitempty"`
	InstallationID string       `json:"installation_id,omitempty"`
	DraftRepair    *DraftRepair `json:"draft_repair,omitempty"`
}

type EvidenceWrite struct {
	EvidenceRoot string           `json:"evidence_root"`
	Document     EvidenceDocument `json:"document"`
}

type EvidenceDocument struct {
	SchemaVersion int               `json:"schema_version"`
	Scope         Scope             `json:"scope"`
	EpochID       string            `json:"epoch_id"`
	TaskID        string            `json:"task_id"`
	SubmissionID  string            `json:"submission_id"`
	RequestDigest string            `json:"request_digest"`
	BaseRevision  string            `json:"base_revision"`
	AttemptID     string            `json:"attempt_id"`
	Message       string            `json:"message"`
	Run           RunRef            `json:"run"`
	Process       *ProcessProgress  `json:"process,omitempty"`
	Delivery      *DeliveryProgress `json:"delivery,omitempty"`
}

var slug = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

// IsSlug reports whether a string uses the stable repository identifier syntax.
func IsSlug(s string) bool {
	return slug.MatchString(s)
}

func (s Scope) Validate() error {
	if !IsSlug(s.ProjectID) || !IsSlug(s.RepositoryID) || !IsSlug(s.SourceID) {
		return Reject(CodeInvalid, "project, repository, and source IDs must be lowercase ASCII slugs of 1 to 64 characters")
	}
	return nil
}

// ValidateEpoch checks the shared, half-open enrollment window without
// requiring a Temporal route for a single local operation.
func ValidateEpoch(epochID string, issuedAt, expiresAt, now time.Time) error {
	if !slug.MatchString(epochID) || !canonicalTime(issuedAt) || !canonicalTime(expiresAt) ||
		!issuedAt.Before(expiresAt) || expiresAt.Sub(issuedAt) > MaxEpoch {
		return Reject(CodeInvalid, "enrollment must name an epoch with a UTC window of at most 24 hours")
	}
	if now.Before(issuedAt) {
		return Reject(CodeInvalid, "enrollment epoch has not started")
	}
	if !now.Before(expiresAt) {
		return Reject(CodeExpired, "enrollment epoch has expired")
	}
	return nil
}

func (e Enrollment) Validate(now time.Time) error {
	if e.SchemaVersion != Version {
		return Reject(CodeInvalid, "unsupported enrollment version")
	}
	if err := e.Scope.Validate(); err != nil {
		return err
	}
	if err := ValidateEpoch(e.EpochID, e.IssuedAt, e.ExpiresAt, now); err != nil {
		return err
	}
	if !opaque(e.BaseRevision, 256) || !opaque(e.RepositoryPath, 4096) ||
		!opaque(e.TemporalAddress, 256) || !opaque(e.Namespace, 256) ||
		!opaque(e.TaskQueue, 256) || !opaque(e.EvidenceRoot, 4096) {
		return Reject(CodeInvalid, "enrollment requires a base revision and complete repository, Temporal, and evidence routing")
	}
	expectedQueue := ExpectedTaskQueue(e.EvidenceRoot)
	if e.Worker != nil {
		if err := e.Worker.Validate(); err != nil {
			return err
		}
		expectedQueue = ExpectedWorkerTaskQueue(e.EvidenceRoot, e.Scope, *e.Worker)
	}
	if e.Delivery != nil {
		if e.Worker != nil || !IsDigest(e.Delivery.ConfigSHA256) || !validDeliveryTask(e.Delivery.File, e.Delivery.TaskSHA256) ||
			(e.Delivery.FundedPublicTask && e.Delivery.TaskSHA256 == "") {
			return Reject(CodeInvalid, "delivery enrollment requires one independently reviewed configuration")
		}
		if g := e.Delivery.RepairGrant; g != (DraftRepairGrant{}) && (g.Validate() != nil ||
			e.Delivery.TaskSHA256 == "" || e.Delivery.FundedPublicTask || !g.LocalHandoff.ValidFor(e.Delivery.File, e.Delivery.TaskSHA256)) {
			return Reject(CodeInvalid, "invalid repair grant or unsupported delivery")
		}
		expectedQueue = ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
	}
	if e.TaskQueue != expectedQueue {
		return Reject(CodeConflict, "fixture task queue does not match its enrolled evidence, scope and worker route")
	}
	return nil
}

// ExpectedTaskQueue binds one fixture queue to its canonical evidence directory.
func ExpectedTaskQueue(evidenceRoot string) string {
	return "factory-fixture-v1-" + SHA256([]byte(evidenceRoot))
}

// PollQueue partitions installed work from legacy workers even when the
// original enrollment and evidence root are identical.
func (e Enrollment) PollQueue(installationID string) string {
	if installationID == "" {
		return e.TaskQueue
	}
	return "factory-installed-v1-" + SHA256([]byte(installationID+":"+e.WorkflowID()+":"+e.TaskQueue))
}

func (m Manifest) Validate(e Enrollment, now time.Time) error {
	if err := e.Validate(now); err != nil {
		return err
	}
	if m.SchemaVersion != Version {
		return Reject(CodeInvalid, "unsupported task manifest version")
	}
	if m.Scope != e.Scope || m.EpochID != e.EpochID || m.BaseRevision != e.BaseRevision {
		return Reject(CodeConflict, "manifest scope, epoch, or base revision does not match enrollment")
	}
	if !slug.MatchString(m.TaskID) || !slug.MatchString(m.SubmissionID) {
		return Reject(CodeInvalid, "task and submission IDs must be lowercase ASCII slugs of 1 to 64 characters")
	}
	if !canonicalTime(m.IssuedAt) || m.IssuedAt.Before(e.IssuedAt) || m.IssuedAt.After(now) {
		return Reject(CodeInvalid, "manifest issuance must be in UTC within its current enrollment epoch")
	}
	if !validMessage(m.Message) || m.DelaySeconds < 0 || m.DelaySeconds > MaxDelay {
		return Reject(CodeInvalid, "fixture message or delay exceeds its limit")
	}
	if m.ExecuteWorker && e.Worker == nil {
		return Reject(CodeInvalid, "worker execution requires independently pinned enrollment")
	}
	if m.DeliverCandidate != (e.Delivery != nil) || m.DeliverCandidate && (m.ExecuteWorker || m.DelaySeconds != 0) {
		return Reject(CodeInvalid, "candidate delivery requires its exact enrolled route and no fixture execution")
	}
	if e.Delivery != nil && e.Delivery.RepairGrant != (DraftRepairGrant{}) {
		digest, err := Digest(m)
		if err != nil || digest != e.Delivery.RepairGrant.ManifestSHA256 {
			return Reject(CodeConflict, "repair enrollment requires the exact submission")
		}
	}
	if m.RequireClarification && !m.DeliverCandidate {
		return Reject(CodeInvalid, "clarification requires enrolled candidate delivery")
	}
	if m.SourceURI != "" && !validURI(m.SourceURI) {
		return Reject(CodeInvalid, "source_uri must be a bounded absolute URI without credentials")
	}
	return nil
}

func (d EvidenceDocument) Validate() error {
	if d.SchemaVersion != Version || d.Scope.Validate() != nil ||
		!slug.MatchString(d.EpochID) || !slug.MatchString(d.TaskID) || !slug.MatchString(d.SubmissionID) ||
		!opaque(d.AttemptID, 256) || !opaque(d.Run.WorkflowID, 256) || !opaque(d.Run.RunID, 256) ||
		!opaque(d.BaseRevision, 256) || !IsDigest(d.RequestDigest) || !validMessage(d.Message) {
		return Reject(CodeInvalid, "invalid fixture evidence document")
	}
	if p := d.Delivery; p != nil {
		c := p.Call
		if d.Process != nil || c.Validate() != nil || c.Scope != d.Scope || c.Run != d.Run || c.RequestSHA256 != d.RequestDigest ||
			c.BaseRevision != d.BaseRevision || c.Stage != DeliveryHandoff || p.State != "SUCCEEDED" ||
			p.Receipt == nil || p.Receipt.Outcome != DeliveryAccepted {
			return Reject(CodeConflict, "delivery evidence differs from the approved handoff")
		}
		return c.CheckResult(*p.Receipt)
	}
	if p := d.Process; p != nil {
		if p.Receipt == nil || p.State != "SUCCEEDED" || p.Receipt.LeaseOccupied ||
			p.Call.Request.Ref.Scope != d.Scope || p.Call.Request.Ref.Run != d.Run ||
			p.Call.Request.Ref.AttemptID != d.AttemptID || p.Receipt.Observation == nil ||
			p.Receipt.Observation.ExitCode == nil || *p.Receipt.Observation.ExitCode != 0 {
			return Reject(CodeConflict, "process evidence does not prove a successful stopped launch")
		}
		return p.Call.CheckReceipt(*p.Receipt)
	}
	return nil
}

func canonicalTime(t time.Time) bool {
	return !t.IsZero() && t.Location() == time.UTC
}

func opaque(s string, limit int) bool {
	return len(s) > 0 && len(s) <= limit && strings.TrimSpace(s) == s && utf8.ValidString(s) &&
		!strings.ContainsFunc(s, unicode.IsControl)
}

func validMessage(s string) bool {
	return len(s) <= MaxMessage && utf8.ValidString(s)
}

func validURI(s string) bool {
	if !opaque(s, 2048) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.IsAbs() && u.User == nil && (u.Host != "" || u.Opaque != "")
}

// IsDigest reports whether s is a canonical lowercase SHA-256 digest.
func IsDigest(s string) bool {
	if len(s) != sha256.Size*2 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Digest hashes the canonical JSON representation of a validated versioned struct.
func Digest(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode digest input: %w", err)
	}
	return SHA256(data), nil
}

func SHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type workflowIdentity struct {
	Version      int    `json:"version"`
	Scope        Scope  `json:"scope"`
	EpochID      string `json:"epoch_id"`
	TaskID       string `json:"task_id,omitempty"`
	SubmissionID string `json:"submission_id,omitempty"`
}

func (e Enrollment) WorkflowID() string {
	return workflowID("fixture-enrollment", workflowIdentity{Version: e.SchemaVersion, Scope: e.Scope, EpochID: e.EpochID})
}

func (m Manifest) WorkflowID() string {
	return workflowID("fixture-run", workflowIdentity{
		Version: m.SchemaVersion, Scope: m.Scope, EpochID: m.EpochID, TaskID: m.TaskID, SubmissionID: m.SubmissionID,
	})
}

func workflowID(prefix string, identity workflowIdentity) string {
	// The identity struct contains only JSON-safe strings and integers.
	digest, _ := Digest(identity)
	return prefix + "-" + digest
}
