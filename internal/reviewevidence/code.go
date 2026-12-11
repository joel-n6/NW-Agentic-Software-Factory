package reviewevidence

import (
	"bytes"
	"encoding/json/v2"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type CodeTarget struct {
	Directory        string
	Base             string
	Head             string
	Version          string
	ProvenanceSHA256 string
	CompletionSHA256 string
}

type CodeEvidence struct {
	SchemaVersion    int    `json:"schema_version"`
	State            string `json:"state"`
	Base             string `json:"base_sha"`
	Head             string `json:"head_sha"`
	Version          string `json:"producer_version"`
	Model            string `json:"model"`
	SessionID        string `json:"session_id"`
	ProvenanceSHA256 string `json:"provenance_sha256"`
	CompletionSHA256 string `json:"completion_sha256"`
	LogSHA256        string `json:"review_log_sha256"`
}

// InspectCode checks the factory's captured official CLI review. These local
// sidecars and the transcript permit a digest match, not reviewer attestation
// or inference of a passing outcome from text.
func InspectCode(target CodeTarget) (CodeEvidence, error) {
	var out CodeEvidence
	if !commitID.MatchString(target.Base) || !commitID.MatchString(target.Head) || target.Base == target.Head ||
		!reviewerMetadata.MatchString(target.Version) || !contracts.IsDigest(target.ProvenanceSHA256) ||
		!contracts.IsDigest(target.CompletionSHA256) {
		return out, contracts.Reject(contracts.CodeInvalid, "supply the exact review diff, version and capture digests")
	}
	root, err := openArtifactRoot(target.Directory)
	if err != nil {
		return out, err
	}
	defer root.Close()
	provenance, err := readArtifact(root, "provenance.json")
	if err != nil {
		return out, err
	}
	completion, err := readArtifact(root, "verify-after.json")
	if err != nil {
		return out, err
	}
	if contracts.SHA256(provenance) != target.ProvenanceSHA256 || contracts.SHA256(completion) != target.CompletionSHA256 {
		return out, contracts.Reject(contracts.CodeConflict, "review receipts differ from the expected digests")
	}
	var started struct {
		Base        string `json:"base"`
		Head        string `json:"head"`
		Version     string `json:"version"`
		Model       string `json:"model"`
		Approval    string `json:"approval"`
		Sandbox     string `json:"sandbox"`
		CleanBefore bool   `json:"clean_before"`
	}
	var finished struct {
		Base       string `json:"base"`
		Head       string `json:"head"`
		CleanAfter bool   `json:"clean_after"`
		LogSHA256  string `json:"review_log_sha256"`
	}
	if json.Unmarshal(provenance, &started) != nil || json.Unmarshal(completion, &finished) != nil ||
		started.Base != target.Base || started.Head != target.Head || started.Version != target.Version ||
		finished.Base != target.Base || finished.Head != target.Head || !started.CleanBefore || !finished.CleanAfter ||
		started.Approval != "never" || started.Sandbox != "read-only" || !reviewerMetadata.MatchString(started.Model) ||
		!contracts.IsDigest(finished.LogSHA256) {
		return out, contracts.Reject(contracts.CodeConflict, "review receipts do not confirm a clean, exact read-only Codex review")
	}
	status, err := readArtifact(root, "status")
	if err != nil {
		return out, err
	}
	if !bytes.Equal(status, []byte("0\n")) {
		return out, contracts.Reject(contracts.CodeConflict, "review capture did not record a successful CLI exit")
	}
	log, err := readArtifact(root, "review.log")
	if err != nil {
		return out, err
	}
	if contracts.SHA256(log) != finished.LogSHA256 {
		return out, contracts.Reject(contracts.CodeConflict, "review transcript differs from the completion receipt")
	}
	session := reviewSession(log, started.Version, started.Model)
	if session == "" {
		return out, contracts.Reject(contracts.CodeConflict, "review transcript header differs from the captured CLI identity")
	}
	return CodeEvidence{SchemaVersion: contracts.Version, State: "evidence_matched", Base: target.Base, Head: target.Head,
		Version: target.Version, Model: started.Model, SessionID: session, ProvenanceSHA256: target.ProvenanceSHA256,
		CompletionSHA256: target.CompletionSHA256, LogSHA256: finished.LogSHA256}, nil
}

func reviewSession(log []byte, version, model string) string {
	const start = "OpenAI Codex v"
	head, _, separated := bytes.Cut(log[:min(len(log), 8192)], []byte("\nuser\n"))
	if !separated || !bytes.HasPrefix(head, []byte(start+version+"\n")) {
		return ""
	}
	fields := make(map[string]string)
	for line := range strings.SplitSeq(string(head), "\n") {
		key, value, found := strings.Cut(line, ": ")
		switch key {
		case "model", "sandbox", "approval", "session id":
			if !found || value == "" || fields[key] != "" {
				return ""
			}
			fields[key] = value
		}
	}
	if fields["model"] != model || fields["sandbox"] != "read-only" ||
		fields["approval"] != "never" || !reviewerMetadata.MatchString(fields["session id"]) {
		return ""
	}
	return fields["session id"]
}
