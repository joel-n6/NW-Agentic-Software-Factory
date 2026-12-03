package contracts

import (
	"strings"
	"unicode/utf8"
)

const (
	CheckFixturePath        = "percent.py"
	PythonStdoutLimit       = "stdout_limit"
	MaxCandidateCheckSource = 8 * 1024
)

func ValidCandidateCheckSource(source string) bool {
	return len(source) > 0 && len(source) <= MaxCandidateCheckSource && utf8.ValidString(source) && !strings.ContainsRune(source, 0)
}

// CandidateCheck identifies a snapshot and an independent trusted check within
// the same reviewed run. The verifier receives only the pinned source blob.
type CandidateCheck struct {
	Builder           LaunchRef `json:"builder"`
	EnrollmentSHA256  string    `json:"enrollment_sha256"`
	BaseRevision      string    `json:"base_revision"`
	CandidateRevision string    `json:"candidate_revision"`
	TreeObjectID      string    `json:"tree_object_id"`
	SourceSHA256      string    `json:"source_sha256"`
	CheckSHA256       string    `json:"check_sha256"`
	File              string    `json:"file,omitempty"`
}

func (c CandidateCheck) valid(ref LaunchRef) bool {
	return c.Builder.Validate() == nil && c.Builder.Scope == ref.Scope && c.Builder.Run == ref.Run &&
		((c.Builder.StepID == "builder" && ref.StepID == "verifier") ||
			(c.Builder.StepID == "builder-repair" && ref.StepID == "verifier-repair" && c.Builder.AttemptID == ref.AttemptID)) &&
		IsDigest(c.EnrollmentSHA256) && opaque(c.BaseRevision, 128) &&
		opaque(c.CandidateRevision, 128) && opaque(c.TreeObjectID, 128) &&
		IsDigest(c.SourceSHA256) && IsDigest(c.CheckSHA256) && (c.File == "" || PythonCheckPath(c.File))
}

type CandidateCheckResult struct {
	BindingSHA256  string `json:"binding_sha256"`
	Verdict        string `json:"verdict"`
	ObservedSHA256 string `json:"observed_sha256"`
	FailureReason  string `json:"failure_reason,omitempty"`
}

func (o RunnerObservation) validateVerification(in LaunchInvocation) error {
	check := in.Request.Verification
	result := o.Verification
	if result == nil {
		if check != nil && o.State == LaunchExited && o.ExitCode != nil && *o.ExitCode <= 1 {
			return Reject(CodeUnknown, "candidate verification result remains unconfirmed")
		}
		return nil
	}
	if check == nil || o.State != LaunchExited || !o.StopProof.Complete() || o.ExitCode == nil {
		return Reject(CodeConflict, "candidate verification requires the exact completed launch and stop proof")
	}
	if result.FailureReason != "" && (result.FailureReason != PythonStdoutLimit || check.File == "" || result.Verdict != "failed") {
		return Reject(CodeConflict, "stdout limit evidence requires a failed Python CLI check")
	}
	digest, err := Digest(check)
	observed := *o.ExitCode == 0 && IsDigest(result.ObservedSHA256) && result.ObservedSHA256 == o.Output.StdoutSHA256 &&
		!o.Output.Truncated && (result.Verdict == "passed" || result.Verdict == "failed")
	if err != nil || digest != result.BindingSHA256 || !observed {
		return Reject(CodeConflict, "candidate verification differs from the approved binding or exit status")
	}
	return nil
}
