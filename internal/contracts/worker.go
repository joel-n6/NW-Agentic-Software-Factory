package contracts

import "time"

const (
	KindFixture     = "deterministic-fixture"
	MaxLaunchOutput = 64 * 1024
	MaxLaunchWindow = 10 * time.Minute

	LaunchPending       = "pending"
	LaunchRunning       = "running"
	LaunchExited        = "exited"
	LaunchStopped       = "stopped"
	LaunchUnknown       = "unknown"
	LaunchCancelPending = "cancel_pending"

	OutputCaptured = "captured"
	OutputUnknown  = "unknown"
	OutputError    = "error"
)

// LaunchRef identifies one authorized launch of a workflow step. The entire
// identity is bound to backend requests, observations, and stop proofs.
type LaunchRef struct {
	Scope     Scope  `json:"scope"`
	Run       RunRef `json:"run"`
	StepID    string `json:"step_id"`
	AttemptID string `json:"attempt_id"`
	LaunchID  string `json:"launch_id"`
}

func (r LaunchRef) Validate() error {
	if err := r.Scope.Validate(); err != nil {
		return err
	}
	if !opaque(r.Run.WorkflowID, 256) || !opaque(r.Run.RunID, 256) || !slug.MatchString(r.StepID) ||
		!slug.MatchString(r.AttemptID) || !slug.MatchString(r.LaunchID) {
		return Reject(CodeInvalid, "launch requires the run IDs and lowercase step, attempt, and launch slugs")
	}
	return nil
}

// LaunchRequest contains only typed fixture parameters. Credential, command,
// environment, path, and network selection are runner-owned configuration.
type LaunchRequest struct {
	SchemaVersion  int       `json:"schema_version"`
	Ref            LaunchRef `json:"ref"`
	Kind           string    `json:"kind"`
	RunnerID       string    `json:"runner_id"`
	BootID         string    `json:"boot_id"`
	IssuedAt       time.Time `json:"issued_at"`
	Deadline       time.Time `json:"deadline"`
	OutputLimit    int       `json:"output_limit"`
	FixtureSeconds int       `json:"fixture_seconds"`
}

func (r LaunchRequest) Validate() error {
	if err := r.Ref.Validate(); err != nil {
		return err
	}
	if r.SchemaVersion != Version || r.Kind != KindFixture || !slug.MatchString(r.RunnerID) ||
		!slug.MatchString(r.BootID) {
		return Reject(CodeInvalid, "unsupported launch contract, kind, or runner identity")
	}
	if !canonicalTime(r.IssuedAt) || !canonicalTime(r.Deadline) || !r.IssuedAt.Before(r.Deadline) ||
		r.Deadline.Sub(r.IssuedAt) > MaxLaunchWindow {
		return Reject(CodeInvalid, "launch window must be positive, UTC, and at most 10 minutes")
	}
	if r.OutputLimit < 1 || r.OutputLimit > MaxLaunchOutput || r.FixtureSeconds < 0 || r.FixtureSeconds > MaxDelay {
		return Reject(CodeInvalid, "fixture duration and combined output must fit their launch limits")
	}
	return nil
}

// LaunchInvocation adds deterministic, systemd-safe identities to the validated
// request. A backend must independently check its live runner and boot ID.
type LaunchInvocation struct {
	Request       LaunchRequest `json:"request"`
	RequestDigest string        `json:"request_digest"`
	UnitName      string        `json:"unit_name"`
}

func (r LaunchRequest) Invocation() (LaunchInvocation, error) {
	if err := r.Validate(); err != nil {
		return LaunchInvocation{}, err
	}
	requestDigest, err := Digest(r)
	if err != nil {
		return LaunchInvocation{}, err
	}
	unitDigest, err := Digest(r.Ref)
	if err != nil {
		return LaunchInvocation{}, err
	}
	return LaunchInvocation{Request: r, RequestDigest: requestDigest, UnitName: "factory-" + unitDigest + ".service"}, nil
}

// OutputSummary reports only bounded capture metadata, never console text.
type OutputSummary struct {
	Status       string `json:"status"`
	StdoutBytes  int    `json:"stdout_bytes"`
	StderrBytes  int    `json:"stderr_bytes"`
	Truncated    bool   `json:"truncated"`
	StdoutSHA256 string `json:"stdout_sha256,omitempty"`
	StderrSHA256 string `json:"stderr_sha256,omitempty"`
}

// StopProof applies only to this exact invocation and boot. StartFenced is
// durable backend evidence that a delayed start cannot recreate the process
// after the unit and cgroup have been observed absent.
type StopProof struct {
	UnitAbsent   bool `json:"unit_absent"`
	CgroupAbsent bool `json:"cgroup_absent"`
	StartFenced  bool `json:"start_fenced"`
}

func (p *StopProof) Complete() bool {
	return p != nil && p.UnitAbsent && p.CgroupAbsent && p.StartFenced
}

// RunnerObservation is evidence returned by the trusted runner. Exit and missing
// liveness do not by themselves prove the guest cgroup is gone.
type RunnerObservation struct {
	Ref           LaunchRef     `json:"ref"`
	RequestDigest string        `json:"request_digest"`
	RunnerID      string        `json:"runner_id"`
	BootID        string        `json:"boot_id"`
	UnitName      string        `json:"unit_name"`
	InvocationID  string        `json:"invocation_id,omitempty"`
	State         string        `json:"state"`
	ObservedAt    time.Time     `json:"observed_at"`
	HeartbeatAt   *time.Time    `json:"heartbeat_at,omitempty"`
	ExitCode      *int          `json:"exit_code,omitempty"`
	Output        OutputSummary `json:"output"`
	StopProof     *StopProof    `json:"stop_proof,omitempty"`
}

func (o RunnerObservation) Validate(in LaunchInvocation) error {
	r := in.Request
	if o.Ref != r.Ref || o.RequestDigest != in.RequestDigest || o.RunnerID != r.RunnerID ||
		o.BootID != r.BootID || o.UnitName != in.UnitName {
		return Reject(CodeConflict, "runner observation belongs to a different launch or boot")
	}
	if !canonicalTime(o.ObservedAt) || o.ObservedAt.Before(r.IssuedAt) ||
		(o.InvocationID != "" && !slug.MatchString(o.InvocationID)) {
		return Reject(CodeInvalid, "invalid observation time or invocation identity")
	}
	switch o.State {
	case LaunchRunning, LaunchExited:
		if o.InvocationID == "" {
			return Reject(CodeInvalid, "running and exited observations require the exact invocation identity")
		}
	case LaunchStopped:
		if !o.StopProof.Complete() {
			return Reject(CodeUnknown, "stopped observation lacks complete backend proof")
		}
	case LaunchUnknown:
	default:
		return Reject(CodeInvalid, "unsupported runner state")
	}
	if o.StopProof != nil && o.State != LaunchStopped && o.State != LaunchExited {
		return Reject(CodeInvalid, "stop proof is incompatible with runner state")
	}
	if o.HeartbeatAt != nil && (o.State != LaunchRunning || !canonicalTime(*o.HeartbeatAt) ||
		o.HeartbeatAt.Before(r.IssuedAt) || o.HeartbeatAt.After(o.ObservedAt)) {
		return Reject(CodeInvalid, "invalid heartbeat time")
	}
	if o.ExitCode != nil && ((o.State != LaunchExited && o.State != LaunchStopped) ||
		*o.ExitCode < 0 || *o.ExitCode > 255) {
		return Reject(CodeInvalid, "invalid exit status")
	}
	return o.Output.validate(r.OutputLimit)
}

func (o OutputSummary) validate(limit int) error {
	switch o.Status {
	case OutputCaptured:
	case OutputUnknown, OutputError:
		if o.StdoutBytes != 0 || o.StderrBytes != 0 || o.StdoutSHA256 != "" || o.StderrSHA256 != "" || o.Truncated {
			return Reject(CodeInvalid, "uncertain output cannot claim capture data")
		}
	default:
		return Reject(CodeInvalid, "unsupported output state")
	}
	if o.StdoutBytes < 0 || o.StdoutBytes > limit || o.StderrBytes < 0 || o.StderrBytes > limit-o.StdoutBytes ||
		((o.StdoutBytes != 0 || o.StdoutSHA256 != "") && !IsDigest(o.StdoutSHA256)) ||
		((o.StderrBytes != 0 || o.StderrSHA256 != "") && !IsDigest(o.StderrSHA256)) {
		return Reject(CodeInvalid, "invalid or out-of-budget captured output")
	}
	return nil
}

// LaunchReceipt combines host journal state and the last accepted runner
// observation. An occupied lease remains reserved even when the process status
// and output are unknown.
type LaunchReceipt struct {
	SchemaVersion     int                `json:"schema_version"`
	Ref               LaunchRef          `json:"ref"`
	RequestDigest     string             `json:"request_digest"`
	RunnerID          string             `json:"runner_id"`
	BootID            string             `json:"boot_id"`
	UnitName          string             `json:"unit_name"`
	State             string             `json:"state"`
	CheckedAt         time.Time          `json:"checked_at"`
	Deadline          time.Time          `json:"deadline"`
	DeadlineElapsed   bool               `json:"deadline_elapsed"`
	CancelRequestedAt *time.Time         `json:"cancel_requested_at,omitempty"`
	LeaseOccupied     bool               `json:"lease_occupied"`
	Reason            string             `json:"reason,omitempty"`
	Observation       *RunnerObservation `json:"observation,omitempty"`
}
