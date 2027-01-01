// Package evidence stores deterministic fixture artifacts under an operator-owned directory.
package evidence

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	artifactName    = "evidence.json"
	maxArtifactSize = 32 << 10
	// The repair carries a separate owner correction in addition to the
	// original task message. JSON may use six bytes for each input byte.
	maxRepairArtifactSize = 64 << 10
)

// Store anchors writes below Root. Its directories and files are private to the operator.
type Store struct {
	Root string
}

// Write publishes one immutable artifact. A retry may reuse an identical file.
func (s Store) Write(ctx context.Context, doc contracts.EvidenceDocument) (contracts.Artifact, error) {
	if err := ctx.Err(); err != nil {
		return contracts.Artifact{}, err
	}
	payload, err := encodeEvidence(doc)
	if err != nil {
		return contracts.Artifact{}, err
	}
	if err := s.publish(ctx, payload.scopeDir, payload.runDir, payload.data, payload.limit); err != nil {
		return contracts.Artifact{}, err
	}
	return payload.receipt(), nil
}

// RecoverHandoff confirms an existing service handoff after a lost reply. The
// caller must independently verify the admitted decision. A missing artifact
// permits no readback, and this method never publishes evidence.
func (s Store) RecoverHandoff(ctx context.Context, doc contracts.EvidenceDocument) (contracts.Artifact, bool, error) {
	var empty contracts.Artifact
	if err := ctx.Err(); err != nil {
		return empty, false, err
	}
	if doc.Delivery == nil || doc.Delivery.Call.ServiceHandoff == nil {
		return empty, false, contracts.Reject(contracts.CodeInvalid, "recovery requires completed service handoff evidence")
	}
	payload, err := encodeEvidence(doc)
	if err != nil {
		return empty, false, err
	}
	if len(payload.data) > payload.limit {
		return empty, false, contracts.Reject(contracts.CodeInvalid, "encoded evidence exceeds its size limit")
	}
	dir, err := s.openRunDir(payload.scopeDir, payload.runDir, false)
	if errors.Is(err, os.ErrNotExist) {
		return empty, false, nil
	}
	if err != nil {
		return empty, false, contracts.WithCause(contracts.CodeEvidenceLost, "open service handoff for recovery", err)
	}
	defer dir.Close()
	data, err := readFile(dir, payload.limit)
	if errors.Is(err, os.ErrNotExist) {
		return empty, false, nil
	}
	if err != nil {
		return empty, false, contracts.WithCause(contracts.CodeEvidenceLost, "read service handoff for recovery", err)
	}
	if !bytes.Equal(data, payload.data) {
		return empty, false, contracts.Reject(contracts.CodeConflict, "different evidence already exists for this run")
	}
	if err := ctx.Err(); err != nil {
		return empty, false, err
	}
	if err := syncDir(dir); err != nil {
		return empty, false, contracts.WithCause(contracts.CodeEvidenceLost, "persist recovered evidence directory", err)
	}
	if err := ctx.Err(); err != nil {
		return empty, false, err
	}
	return payload.receipt(), true, nil
}

type evidencePayload struct {
	scopeDir string
	runDir   string
	data     []byte
	limit    int
}

func encodeEvidence(doc contracts.EvidenceDocument) (evidencePayload, error) {
	var empty evidencePayload
	if err := doc.Validate(); err != nil {
		return empty, err
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return empty, contracts.WithCause(contracts.CodeInvalid, "encode fixture evidence", err)
	}
	scopeDir, runDir, err := artifactDirs(doc.Scope, doc.EpochID, doc.Run)
	if err != nil {
		return empty, err
	}
	limit := maxArtifactSize
	if doc.Delivery != nil && doc.Delivery.Call.DraftRepair != nil {
		limit = maxRepairArtifactSize
	}
	return evidencePayload{scopeDir: scopeDir, runDir: runDir, data: append(data, '\n'), limit: limit}, nil
}

func (p evidencePayload) receipt() contracts.Artifact {
	return contracts.Artifact{
		RelativePath: path.Join(p.scopeDir, p.runDir, artifactName),
		SHA256:       contracts.SHA256(p.data),
		Size:         int64(len(p.data)),
	}
}

func (s Store) publish(ctx context.Context, scopeDir, runDir string, data []byte, limit int) error {
	if len(data) > limit {
		return contracts.Reject(contracts.CodeInvalid, "encoded evidence exceeds its size limit")
	}
	dir, err := s.openRunDir(scopeDir, runDir, true)
	if err != nil {
		return contracts.WithCause(contracts.CodeEvidenceLost, "open evidence directory", err)
	}
	defer dir.Close()

	tmp := ".pending-" + rand.Text()
	file, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return contracts.WithCause(contracts.CodeEvidenceLost, "create temporary evidence file", err)
	}
	defer dir.Remove(tmp)
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return contracts.WithCause(contracts.CodeEvidenceLost, "persist temporary evidence file", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Linking on the same filesystem publishes the completed bytes without replacing an existing file.
	err = dir.Link(tmp, artifactName)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrExist):
		existing, readErr := readFile(dir, limit)
		if readErr != nil {
			return contracts.WithCause(contracts.CodeEvidenceLost, "read existing evidence for reconciliation", readErr)
		}
		if !bytes.Equal(existing, data) {
			return contracts.Reject(contracts.CodeConflict, "different evidence already exists for this run")
		}
	default:
		return contracts.WithCause(contracts.CodeEvidenceLost, "publish fixture evidence", err)
	}
	if err := syncDir(dir); err != nil {
		return contracts.WithCause(contracts.CodeEvidenceLost, "persist evidence directory", err)
	}
	return nil
}

// Read verifies the artifact named by the trusted admission against its size, digest, and run bindings.
func (s Store) Read(ctx context.Context, admitted contracts.Admission) (contracts.EvidenceDocument, error) {
	if err := ctx.Err(); err != nil {
		return contracts.EvidenceDocument{}, err
	}
	artifact := admitted.Artifact
	limit := maxArtifactSize
	if admitted.DraftRepair != nil {
		limit = maxRepairArtifactSize
	}
	if admitted.SchemaVersion != contracts.Version || artifact == nil ||
		artifact.Size <= 0 || artifact.Size > int64(limit) || !contracts.IsDigest(artifact.SHA256) {
		return contracts.EvidenceDocument{}, contracts.Reject(contracts.CodeEvidenceLost, "admission does not have a valid evidence receipt")
	}
	scopeDir, runDir, err := artifactDirs(admitted.Scope, admitted.EpochID, admitted.Run)
	if err != nil {
		return contracts.EvidenceDocument{}, err
	}
	if artifact.RelativePath != path.Join(scopeDir, runDir, artifactName) {
		return contracts.EvidenceDocument{}, contracts.Reject(contracts.CodeEvidenceLost, "artifact path does not match its admitted scope and run")
	}
	dir, err := s.openRunDir(scopeDir, runDir, false)
	if err != nil {
		return contracts.EvidenceDocument{}, contracts.WithCause(contracts.CodeEvidenceLost, "open admitted evidence directory", err)
	}
	defer dir.Close()

	data, err := readFile(dir, limit)
	if err != nil {
		return contracts.EvidenceDocument{}, contracts.WithCause(contracts.CodeEvidenceLost, "read admitted evidence file", err)
	}
	if int64(len(data)) != artifact.Size || contracts.SHA256(data) != artifact.SHA256 {
		return contracts.EvidenceDocument{}, contracts.Reject(contracts.CodeEvidenceLost, "evidence checksum or size does not match its receipt")
	}
	var doc contracts.EvidenceDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return contracts.EvidenceDocument{}, contracts.WithCause(contracts.CodeEvidenceLost, "decode admitted evidence", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return contracts.EvidenceDocument{}, contracts.Reject(contracts.CodeEvidenceLost, "evidence contains unexpected trailing JSON")
	}
	var repair *contracts.DraftRepair
	if doc.Delivery != nil {
		repair = doc.Delivery.Call.DraftRepair
	}
	if (repair == nil) != (admitted.DraftRepair == nil) || (repair != nil && *repair != *admitted.DraftRepair) {
		return contracts.EvidenceDocument{}, contracts.Reject(contracts.CodeEvidenceLost, "evidence differs from its admitted draft repair")
	}
	if doc.Validate() != nil ||
		doc.Scope != admitted.Scope || doc.EpochID != admitted.EpochID ||
		doc.TaskID != admitted.TaskID || doc.SubmissionID != admitted.SubmissionID ||
		doc.RequestDigest != admitted.RequestDigest || doc.Run != admitted.Run || doc.AttemptID != admitted.AttemptID {
		return contracts.EvidenceDocument{}, contracts.Reject(contracts.CodeEvidenceLost, "evidence bindings do not match the admission")
	}
	if err := ctx.Err(); err != nil {
		return contracts.EvidenceDocument{}, err
	}
	return doc, nil
}

type scopeIdentity struct {
	Scope   contracts.Scope `json:"scope"`
	EpochID string          `json:"epoch_id"`
}

func artifactDirs(scope contracts.Scope, epoch string, run contracts.RunRef) (string, string, error) {
	if err := scope.Validate(); err != nil {
		return "", "", err
	}
	if epoch == "" || len(epoch) > 64 || run.WorkflowID == "" || len(run.WorkflowID) > 256 ||
		run.RunID == "" || len(run.RunID) > 256 {
		return "", "", contracts.Reject(contracts.CodeInvalid, "evidence requires an epoch and exact run identity")
	}
	scopeDir, err := contracts.Digest(scopeIdentity{Scope: scope, EpochID: epoch})
	if err != nil {
		return "", "", err
	}
	runDir, err := contracts.Digest(run)
	return scopeDir, runDir, err
}

func (s Store) openRunDir(scopeDir, runDir string, create bool) (*os.Root, error) {
	if !filepath.IsAbs(s.Root) {
		return nil, errors.New("evidence root must be absolute")
	}
	if create {
		if err := os.MkdirAll(s.Root, 0700); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(s.Root)
	if err != nil {
		return nil, err
	}
	if !privateDirectory(info) {
		return nil, errors.New("evidence root must be a private directory")
	}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := sameDirectory(root, info); err != nil {
		return nil, err
	}

	scope, err := openPrivateDir(root, scopeDir, create)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	return openPrivateDir(scope, runDir, create)
}

func openPrivateDir(root *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := root.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if err := syncDir(root); err != nil {
			return nil, err
		}
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !privateDirectory(info) {
		return nil, errors.New("evidence scope or run path must be a private directory")
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if err := sameDirectory(dir, info); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func privateDirectory(info os.FileInfo) bool {
	return info.IsDir() && info.Mode().Perm()&0077 == 0
}

func sameDirectory(root *os.Root, expected os.FileInfo) error {
	actual, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(actual, expected) || !privateDirectory(actual) {
		return errors.New("evidence directory changed while opening")
	}
	return nil
}

func syncDir(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func readFile(dir *os.Root, limit int) ([]byte, error) {
	info, err := dir.Lstat(artifactName)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("evidence must be a private regular file")
	}
	file, err := dir.Open(artifactName)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(actual, info) || !actual.Mode().IsRegular() ||
		actual.Mode().Perm()&0077 != 0 || actual.Size() > int64(limit) {
		return nil, errors.New("evidence file changed while opening or exceeded its size limit")
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if len(data) > limit {
		return nil, errors.New("evidence file exceeded its size limit")
	}
	return data, err
}
