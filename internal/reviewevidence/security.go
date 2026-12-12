// Package reviewevidence inspects existing reviewer artifacts without
// executing their contents or returning private finding bodies.
package reviewevidence

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

type SecurityTarget struct {
	Directory      string
	Base           string
	Head           string
	Producer       string
	ManifestSHA256 string
}

type SecurityEvidence struct {
	SchemaVersion  int       `json:"schema_version"`
	State          string    `json:"state"`
	Base           string    `json:"base_sha"`
	Head           string    `json:"head_sha"`
	Producer       string    `json:"producer"`
	Version        string    `json:"producer_version"`
	ScanID         string    `json:"scan_id"`
	CompletedAt    time.Time `json:"completed_at"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	FindingsSHA256 string    `json:"findings_sha256"`
	Findings       int       `json:"findings_count"`
	Limitations    int       `json:"limitations_count"`
	ExcludedPaths  int       `json:"excluded_path_count"`
}

type securityManifest struct {
	DocumentType  string `json:"documentType"`
	SchemaVersion string `json:"schemaVersion"`
	Scan          struct {
		ID          string    `json:"id"`
		StartedAt   time.Time `json:"startedAt"`
		CompletedAt time.Time `json:"completedAt"`
		Mode        string    `json:"mode"`
		Status      string    `json:"status"`
		FindingsRef string    `json:"findingsRef"`
		Producer    struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"producer"`
		Target struct {
			Kind     string `json:"kind"`
			Base     string `json:"baseRevision"`
			Head     string `json:"headRevision"`
			Snapshot string `json:"snapshotDigest"`
		} `json:"target"`
		Artifacts []struct {
			Path      string `json:"path"`
			MediaType string `json:"mediaType"`
			SHA256    string `json:"sha256"`
		} `json:"artifacts"`
		Scope struct {
			Limitations *[]jsontext.Value `json:"limitations"`
		} `json:"scope"`
		Review struct {
			ExcludedPaths *[]jsontext.Value `json:"excludedPaths"`
		} `json:"review"`
	} `json:"scan"`
}

var commitID = regexp.MustCompile(`^[0-9a-f]{1,128}$`)
var reviewerMetadata = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

// InspectSecurity matches a sealed plugin branch-diff manifest and findings
// digest against independent operator pins. The plugin files are unsigned.
// An evidence match does not establish coverage or a passing review.
func InspectSecurity(target SecurityTarget) (SecurityEvidence, error) {
	var out SecurityEvidence
	if !filepath.IsAbs(target.Directory) || filepath.Clean(target.Directory) != target.Directory ||
		!commitID.MatchString(target.Base) || !commitID.MatchString(target.Head) || target.Head == target.Base ||
		!reviewerMetadata.MatchString(target.Producer) || !contracts.IsDigest(target.ManifestSHA256) {
		return out, contracts.Reject(contracts.CodeInvalid, "supply an absolute private artifact directory and exact review pins")
	}
	root, err := openArtifactRoot(target.Directory)
	if err != nil {
		return out, err
	}
	defer root.Close()
	manifestBytes, err := readArtifact(root, "scan-manifest.json")
	if err != nil {
		return out, err
	}
	if contracts.SHA256(manifestBytes) != target.ManifestSHA256 {
		return out, contracts.Reject(contracts.CodeConflict, "security manifest does not match the expected digest")
	}
	var manifest securityManifest
	if json.Unmarshal(manifestBytes, &manifest) != nil || manifest.DocumentType != "codex-security.scan-manifest" ||
		manifest.SchemaVersion != "1.0" {
		return out, contracts.Reject(contracts.CodeInvalid, "unsupported Codex Security manifest")
	}
	s := manifest.Scan
	snapshot, ok := strings.CutPrefix(s.Target.Snapshot, "codex-security-snapshot/v1:sha256:")
	if s.Producer.Name != "codex-security-plugin" || s.Producer.Version != target.Producer ||
		s.Target.Kind != "git_diff" || s.Mode != "branch_diff" || s.Status != "completed" ||
		s.Target.Base != target.Base || s.Target.Head != target.Head || !ok || !contracts.IsDigest(snapshot) ||
		!reviewerMetadata.MatchString(s.ID) || s.StartedAt.IsZero() || s.CompletedAt.IsZero() ||
		s.CompletedAt.Before(s.StartedAt) || s.Scope.Limitations == nil || s.Review.ExcludedPaths == nil {
		return out, contracts.Reject(contracts.CodeConflict, "scan is incomplete or differs from the exact branch-diff review pins")
	}
	const findingsName = "findings.json"
	if s.FindingsRef != findingsName {
		return out, contracts.Reject(contracts.CodeInvalid, "security manifest has an unsupported findings reference")
	}
	var pin string
	for _, artifact := range s.Artifacts {
		if artifact.Path != findingsName {
			continue
		}
		if pin != "" || artifact.MediaType != "application/json" || !contracts.IsDigest(artifact.SHA256) {
			return out, contracts.Reject(contracts.CodeInvalid, "security manifest must seal exactly one findings document")
		}
		pin = artifact.SHA256
	}
	findingsBytes, err := readArtifact(root, findingsName)
	if err != nil {
		return out, err
	}
	if pin == "" || contracts.SHA256(findingsBytes) != pin {
		return out, contracts.Reject(contracts.CodeConflict, "security findings differ from the sealed manifest")
	}
	var findings struct {
		DocumentType  string            `json:"documentType"`
		SchemaVersion string            `json:"schemaVersion"`
		ScanID        string            `json:"scanId"`
		Findings      *[]jsontext.Value `json:"findings"`
	}
	if json.Unmarshal(findingsBytes, &findings) != nil || findings.DocumentType != "codex-security.findings" ||
		findings.SchemaVersion != "1.0" || findings.ScanID != s.ID || findings.Findings == nil {
		return out, contracts.Reject(contracts.CodeInvalid, "security findings do not identify the sealed scan")
	}
	return SecurityEvidence{SchemaVersion: contracts.Version, State: "evidence_matched", Base: target.Base, Head: target.Head,
		Producer: s.Producer.Name, Version: s.Producer.Version, ScanID: s.ID, CompletedAt: s.CompletedAt.UTC(),
		ManifestSHA256: target.ManifestSHA256, FindingsSHA256: pin, Findings: len(*findings.Findings),
		Limitations: len(*s.Scope.Limitations), ExcludedPaths: len(*s.Review.ExcludedPaths)}, nil
}

func openArtifactRoot(path string) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, contracts.Reject(contracts.CodeInvalid, "review artifact directory must be an absolute path")
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != os.ModeDir|0700 || !owned(info) {
		return nil, contracts.Reject(contracts.CodeInvalid, "review artifact directory must be owner-only")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, contracts.Reject(contracts.CodeConflict, "review artifact directory changed while opening")
	}
	return root, nil
}

func readArtifact(root *os.Root, name string) ([]byte, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, contracts.Reject(contracts.CodeInvalid, "required review artifact could not be opened")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Mode() != 0600 || !owned(info) || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, contracts.Reject(contracts.CodeInvalid, "review artifact must be a private regular file")
	}
	const maxArtifactBytes = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxArtifactBytes+1))
	if err != nil || len(raw) > maxArtifactBytes {
		return nil, contracts.Reject(contracts.CodeInvalid, "review artifact could not be read within its size limit")
	}
	return raw, nil
}

func owned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && uint64(stat.Uid) == uint64(os.Geteuid())
}
