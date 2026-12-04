package candidate

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

const (
	MaxProposalBytes = contracts.MaxCandidateCheckSource
	OperatorProposal = "operator-supplied"
	WorkerProposal   = "supervised-worker"
	proposalIntent   = "proposal-intent.json"
	proposalResult   = "proposal-result.json"
)

// ProposalScope is the operator's write approval. It may be sealed before the
// builder returns any output, and carries no execution or publication authority.
type ProposalScope struct {
	SchemaVersion    int                 `json:"schema_version"`
	Launch           contracts.LaunchRef `json:"launch"`
	EnrollmentSHA256 string              `json:"enrollment_sha256"`
	WorkspaceSHA256  string              `json:"workspace_sha256"`
	BaseRevision     string              `json:"base_revision"`
	ParentRevision   string              `json:"parent_revision,omitempty"`
	BaseTree         string              `json:"base_tree_object_id"`
	File             string              `json:"file"`
	PreimageSHA256   string              `json:"preimage_sha256"`
}

// ProposalArtifact carries the separate output bytes and attribution. The
// supervised source must be constructed from an already verified worker receipt.
type ProposalArtifact struct {
	Launch contracts.LaunchRef
	Text   []byte
	SHA256 string
	Source string
}

// ProposalReceipt binds an applied builder output to one exact Git candidate.
type ProposalReceipt struct {
	Scope             ProposalScope `json:"scope"`
	ScopeSHA256       string        `json:"scope_sha256"`
	OutputSHA256      string        `json:"output_sha256"`
	OutputSource      string        `json:"output_source"`
	CandidateRevision string        `json:"candidate_revision"`
	Tree              string        `json:"tree_object_id"`
}

// ReadProposalScope loads the private approval supplied by the operator.
func ReadProposalScope(path string) (ProposalScope, error) {
	var scope ProposalScope
	directory, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return scope, contracts.WithCause(contracts.CodeInvalid, "cannot open private proposal scope", err)
	}
	defer directory.Close()
	if err := readRecord(directory, filepath.Base(path), &scope); err != nil {
		return scope, contracts.WithCause(contracts.CodeInvalid, "proposal scope must be a private reviewed record", err)
	}
	return scope, nil
}

// ReadOperatorProposal reads inert content, with no caller-controlled provenance.
func ReadOperatorProposal(path string, ref contracts.LaunchRef) (ProposalArtifact, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ProposalArtifact{}, contracts.WithCause(contracts.CodeInvalid, "cannot open operator proposal", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxProposalBytes {
		return ProposalArtifact{}, contracts.WithCause(contracts.CodeInvalid, "operator proposal requires a bounded regular file", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxProposalBytes+1))
	if err != nil || !proposalText(data) {
		return ProposalArtifact{}, contracts.WithCause(contracts.CodeInvalid, "proposal requires nonempty UTF-8 text within 8 KiB", err)
	}
	return ProposalArtifact{Launch: ref, Text: data, SHA256: contracts.SHA256(data), Source: OperatorProposal}, nil
}

func (s ProposalScope) startingRevision() string {
	if s.ParentRevision != "" {
		return s.ParentRevision
	}
	return s.BaseRevision
}

func proposalText(data []byte) bool {
	return contracts.ValidProposalText(string(data))
}

// ApplyProposal creates a commit using Git objects and an isolated index. It
// installs the expected commit only in the prepared private checkout. An
// existing intent can reconcile that exact commit after an interrupted reply.
func ApplyProposal(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef, scope ProposalScope, output ProposalArtifact) (ProposalReceipt, error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	wanted, key, err := bind(e, ref)
	if err != nil {
		return ProposalReceipt{}, err
	}
	if scope.SchemaVersion != contracts.Version || !contracts.ValidProposalPath(scope.File) || !objectID(scope.BaseTree) ||
		!contracts.IsDigest(scope.WorkspaceSHA256) || !contracts.IsDigest(scope.PreimageSHA256) ||
		!proposalText(output.Text) || output.SHA256 != contracts.SHA256(output.Text) ||
		(output.Source != OperatorProposal && output.Source != WorkerProposal) {
		return ProposalReceipt{}, contracts.Reject(contracts.CodeInvalid, "proposal scope or output is incomplete or invalid")
	}
	if scope.Launch != ref || output.Launch != ref || scope.EnrollmentSHA256 != wanted.EnrollmentSHA256 || scope.BaseRevision != wanted.BaseRevision ||
		output.SHA256 == scope.PreimageSHA256 {
		return ProposalReceipt{}, contracts.Reject(contracts.CodeConflict, "proposal differs from the enrolled launch or leaves the file unchanged")
	}
	root, canonical, err := openRoot(path)
	if err != nil {
		return ProposalReceipt{}, err
	}
	defer root.Close()
	attempt, err := openPrivate(root, key)
	if err != nil {
		return ProposalReceipt{}, contracts.WithCause(contracts.CodeMissingLineage, "candidate attempt is unavailable", err)
	}
	defer attempt.Close()
	lock, err := attempt.OpenFile("intent.json", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ProposalReceipt{}, storageError("cannot pin candidate intent", err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return ProposalReceipt{}, contracts.WithCause(contracts.CodeConflict, "candidate already being changed", err)
	}
	prepared, err := readPrepared(root, canonical, key, wanted)
	if err != nil {
		return ProposalReceipt{}, err
	}
	if prepared.Binding.ParentRevision != scope.ParentRevision || prepared.Tree != scope.BaseTree || prepared.WorkspaceSHA256 != scope.WorkspaceSHA256 {
		return ProposalReceipt{}, contracts.Reject(contracts.CodeConflict, "proposal scope belongs to another checkout or base tree")
	}
	digest, err := contracts.Digest(scope)
	if err != nil {
		return ProposalReceipt{}, err
	}
	expected := ProposalReceipt{Scope: scope, ScopeSHA256: digest, OutputSHA256: output.SHA256, OutputSource: output.Source}
	return applyProposal(ctx, attempt, prepared, e, expected, output.Text)
}

func applyProposal(ctx context.Context, attempt *os.Root, prepared Result, e contracts.Enrollment, expected ProposalReceipt, text []byte) (ProposalReceipt, error) {
	var planned ProposalReceipt
	err := readRecord(attempt, proposalIntent, &planned)
	if errors.Is(err, fs.ErrNotExist) {
		if err := e.Validate(time.Now().UTC()); err != nil {
			return ProposalReceipt{}, err
		}
		if err := checkProposalBase(ctx, attempt, prepared, expected.Scope); err != nil {
			return ProposalReceipt{}, err
		}
		planned, err = proposeCommit(ctx, attempt, prepared.Worktree, expected, text)
		if err != nil {
			return ProposalReceipt{}, err
		}
		if err := writeRecord(attempt, proposalIntent, planned); err != nil {
			return ProposalReceipt{}, storageError("cannot record proposal intent", err)
		}
	} else if err != nil {
		return ProposalReceipt{}, storageError("cannot verify existing proposal intent", err)
	}
	if planned.Scope != expected.Scope || planned.ScopeSHA256 != expected.ScopeSHA256 || planned.OutputSHA256 != expected.OutputSHA256 ||
		planned.OutputSource != expected.OutputSource || !objectID(planned.CandidateRevision) || !objectID(planned.Tree) {
		return ProposalReceipt{}, contracts.Reject(contracts.CodeConflict, "candidate launch already has a different proposal")
	}
	if err := verifyProposalCommit(ctx, prepared.Worktree, planned); err != nil {
		return ProposalReceipt{}, err
	}
	var stored ProposalReceipt
	if err := readRecord(attempt, proposalResult, &stored); err == nil {
		if stored != planned {
			return ProposalReceipt{}, storageError("stored proposal receipt differs from intent", nil)
		}
		if err := syncDirectory(attempt); err != nil {
			return ProposalReceipt{}, storageError("proposal receipt is unconfirmed", err)
		}
		return stored, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return ProposalReceipt{}, storageError("cannot check prior proposal receipt", err)
	}
	current, err := inspect(ctx, prepared.Worktree, prepared.Binding)
	if err != nil {
		return ProposalReceipt{}, storageError("proposal checkout needs operator reconciliation", err)
	}
	if current.Candidate == planned.Scope.startingRevision() && current.Tree == planned.Scope.BaseTree {
		if err := checkProposalWorktree(attempt, planned.Scope.File, planned.Scope.PreimageSHA256); err != nil {
			return ProposalReceipt{}, err
		}
		if _, err := gitText(ctx, prepared.Worktree, "-c", "core.fsync=all", "checkout", "--quiet", "--detach", "--no-overwrite-ignore", planned.CandidateRevision); err != nil {
			return ProposalReceipt{}, storageError("proposal checkout is unconfirmed", err)
		}
		current, err = inspect(ctx, prepared.Worktree, prepared.Binding)
	}
	if err != nil || current.Candidate != planned.CandidateRevision || current.Tree != planned.Tree {
		return ProposalReceipt{}, storageError("proposal checkout differs from the recorded result", err)
	}
	if err := checkProposalWorktree(attempt, planned.Scope.File, planned.OutputSHA256); err != nil {
		return ProposalReceipt{}, storageError("proposal worktree does not match its committed bytes", err)
	}
	if err := writeRecord(attempt, proposalResult, planned); err != nil {
		return ProposalReceipt{}, storageError("cannot seal proposal receipt", err)
	}
	return planned, nil
}

func checkProposalBase(ctx context.Context, attempt *os.Root, prepared Result, scope ProposalScope) error {
	current, err := inspect(ctx, prepared.Worktree, prepared.Binding)
	if err != nil {
		return err
	}
	if current.Candidate != scope.startingRevision() || current.Tree != scope.BaseTree {
		return contracts.Reject(contracts.CodeConflict, "proposal requires the reviewed base checkout")
	}
	if err := checkProposalFile(ctx, prepared.Worktree, scope.startingRevision(), scope.File, scope.PreimageSHA256); err != nil {
		return err
	}
	return checkProposalWorktree(attempt, scope.File, scope.PreimageSHA256)
}

func checkProposalWorktree(attempt *os.Root, path, digest string) error {
	checkout, err := openPrivate(attempt, "repo")
	if err != nil {
		return contracts.WithCause(contracts.CodeConflict, "prepared proposal checkout is unavailable", err)
	}
	defer checkout.Close()
	for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
		if info, err := checkout.Lstat(parent); err != nil || !info.IsDir() {
			return contracts.WithCause(contracts.CodeConflict, "proposal path must use ordinary tracked directories", err)
		}
	}
	f, err := checkout.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return contracts.WithCause(contracts.CodeConflict, "cannot open the reviewed proposal file", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != 0 || info.Size() > MaxProposalBytes {
		return contracts.WithCause(contracts.CodeConflict, "proposal worktree file is not an ordinary nonexecutable text file", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxProposalBytes+1))
	if err != nil || !proposalText(data) || contracts.SHA256(data) != digest {
		return contracts.WithCause(contracts.CodeConflict, "proposal worktree file differs from its reviewed content", err)
	}
	return nil
}

func checkProposalFile(ctx context.Context, checkout, revision, file, digest string) error {
	_, err := readProposalBlob(ctx, checkout, revision, file, digest)
	return err
}

func readProposalBlob(ctx context.Context, checkout, revision, file, digest string) ([]byte, error) {
	data, err := readRegularProposalBlob(ctx, checkout, revision, file)
	if err != nil {
		return nil, err
	}
	if contracts.SHA256(data) != digest {
		return nil, contracts.Reject(contracts.CodeConflict, "proposal file differs from its reviewed text digest")
	}
	return data, nil
}

func readRegularProposalBlob(ctx context.Context, checkout, revision, file string) ([]byte, error) {
	entry, err := gitOutput(ctx, checkout, 1024, "ls-tree", "-z", revision, "--", file)
	meta, name, separated := strings.Cut(string(entry), "\t")
	fields := strings.Fields(meta)
	if err != nil || !separated || name != file+"\x00" || len(fields) != 3 || fields[0] != "100644" || fields[1] != "blob" || !objectID(fields[2]) {
		return nil, contracts.WithCause(contracts.CodeConflict, "proposal requires one existing nonexecutable tracked file", err)
	}
	data, err := gitOutput(ctx, checkout, MaxProposalBytes, "cat-file", "blob", fields[2])
	if err != nil || !proposalText(data) {
		return nil, contracts.WithCause(contracts.CodeConflict, "proposal file differs from its reviewed text digest", err)
	}
	return data, nil
}

func proposeCommit(ctx context.Context, attempt *os.Root, checkout string, receipt ProposalReceipt, text []byte) (ProposalReceipt, error) {
	scratch := ".proposal-index-" + rand.Text()
	if err := attempt.Mkdir(scratch, 0o700); err != nil {
		return ProposalReceipt{}, storageError("cannot stage proposal index", err)
	}
	defer attempt.RemoveAll(scratch)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(attempt.Name(), scratch, "index"),
		"GIT_AUTHOR_NAME=Factory Proposal", "GIT_AUTHOR_EMAIL=factory-proposal@example.invalid",
		"GIT_COMMITTER_NAME=Factory Proposal", "GIT_COMMITTER_EMAIL=factory-proposal@example.invalid"}
	git := func(input io.Reader, args ...string) (string, error) {
		var out bytes.Buffer
		args = append([]string{"-c", "core.fsync=all", "-c", "commit.gpgsign=false"}, args...)
		err := runGitConfigured(ctx, checkout, input, &boundedWriter{target: &out, remaining: 4096}, env, args...)
		return strings.TrimSuffix(out.String(), "\n"), err
	}
	if _, err := git(nil, "read-tree", receipt.Scope.startingRevision()); err != nil {
		return ProposalReceipt{}, storageError("cannot populate the isolated proposal index", err)
	}
	blob, err := git(bytes.NewReader(text), "hash-object", "-w", "--no-filters", "--stdin")
	if err != nil || !objectID(blob) {
		return ProposalReceipt{}, storageError("cannot write proposal bytes as a Git blob", err)
	}
	if _, err := git(nil, "update-index", "--cacheinfo", "100644,"+blob+","+receipt.Scope.File); err != nil {
		return ProposalReceipt{}, storageError("cannot set the sole approved index entry", err)
	}
	receipt.Tree, err = git(nil, "write-tree")
	if err != nil || !objectID(receipt.Tree) || receipt.Tree == receipt.Scope.BaseTree {
		return ProposalReceipt{}, storageError("cannot produce the proposed candidate tree", err)
	}
	receipt.CandidateRevision, err = git(nil, "commit-tree", receipt.Tree, "-p", receipt.Scope.startingRevision(),
		"-m", "Apply scoped builder proposal", "-m", "Proposal scope: "+receipt.ScopeSHA256+"\nOutput SHA-256: "+receipt.OutputSHA256)
	if err != nil || !objectID(receipt.CandidateRevision) {
		return ProposalReceipt{}, storageError("cannot write the proposed candidate commit", err)
	}
	return receipt, nil
}

func verifyProposalCommit(ctx context.Context, checkout string, receipt ProposalReceipt) error {
	revision := receipt.CandidateRevision
	if err := verifyProposalLineage(ctx, checkout, receipt.Scope.BaseRevision, receipt.Scope.ParentRevision, revision, receipt.Scope.File); err != nil {
		return storageError("candidate Git lineage differs from the recorded proposal", err)
	}
	tree, err := gitText(ctx, checkout, "rev-parse", "--verify", revision+"^{tree}")
	if err != nil || tree != receipt.Tree {
		return storageError("candidate tree differs from the proposal receipt", err)
	}
	return checkProposalFile(ctx, checkout, revision, receipt.Scope.File, receipt.OutputSHA256)
}

// verifyProposalLineage keeps both edits inside the original approved file
// and confirms that the repair commit has only the reviewed draft as parent.
func verifyProposalLineage(ctx context.Context, repo, base, parent, revision, file string) error {
	if parent == "" {
		parent = base
	} else {
		if matches, err := matchesProposalParent(ctx, repo, base, parent); err != nil || !matches {
			return contracts.WithCause(contracts.CodeConflict, "repair parent differs from the original enrolled change", err)
		}
		if matches, err := matchesProposalChangedFile(ctx, repo, base, parent, file); err != nil || !matches {
			return contracts.WithCause(contracts.CodeConflict, "repair parent changed paths outside the exact approval", err)
		}
	}
	if matches, err := matchesProposalParent(ctx, repo, parent, revision); err != nil || !matches {
		return contracts.WithCause(contracts.CodeConflict, "candidate differs from the direct reviewed parent", err)
	}
	if matches, err := matchesProposalChangedFile(ctx, repo, parent, revision, file); err != nil || !matches {
		return contracts.WithCause(contracts.CodeConflict, "candidate differs from its single reviewed file change", err)
	}
	if parent != base {
		if matches, err := matchesProposalChangedFile(ctx, repo, base, revision, file); err != nil || !matches {
			return contracts.WithCause(contracts.CodeConflict, "repair tree differs from its single enrolled file change", err)
		}
	}
	return nil
}

func matchesProposalParent(ctx context.Context, repo, base, candidate string) (bool, error) {
	lineage, err := gitText(ctx, repo, "rev-list", "--parents", "-n", "1", candidate)
	return lineage == candidate+" "+base, err
}

func matchesProposalChangedFile(ctx context.Context, repo, base, candidate, file string) (bool, error) {
	changed, err := gitOutput(ctx, repo, 1024, "diff-tree", "--no-commit-id", "--no-renames", "-r", "--name-status", "-z", base, candidate)
	return string(changed) == "M\x00"+file+"\x00", err
}

// ReadAppliedProposal verifies the published result without applying a new
// proposal. The exact expected parent, file, tree and HEAD are read back.
func ReadAppliedProposal(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef) (ProposalReceipt, error) {
	return readAppliedProposal(ctx, path, e, ref, true, true)
}

// ReadCurrentProposalEvidence checks the strict live checkout without syncing
// candidate publication. It is for the owner report, which cannot publish.
func ReadCurrentProposalEvidence(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef) (ProposalReceipt, error) {
	return readAppliedProposal(ctx, path, e, ref, true, false)
}

// ReadRetainedProposal verifies the exact stored receipt and Git objects for
// historical evidence without requiring the current index or HEAD to match.
func ReadRetainedProposal(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef) (ProposalReceipt, error) {
	return readAppliedProposal(ctx, path, e, ref, false, false)
}

func readAppliedProposal(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef, requireCurrent, confirmPublication bool) (ProposalReceipt, error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	wanted, key, err := bind(e, ref)
	if err != nil {
		return ProposalReceipt{}, err
	}
	root, canonical, err := openRoot(path)
	if err != nil {
		return ProposalReceipt{}, err
	}
	defer root.Close()
	attempt, err := openPrivate(root, key)
	if err != nil {
		return ProposalReceipt{}, storageError("cannot read proposal lineage", err)
	}
	defer attempt.Close()
	var planned, result ProposalReceipt
	if err := readRecord(attempt, proposalIntent, &planned); err != nil {
		return ProposalReceipt{}, storageError("cannot read exact proposal intent", err)
	}
	if err := readRecord(attempt, proposalResult, &result); err != nil {
		return ProposalReceipt{}, storageError("cannot read applied proposal receipt", err)
	}
	scope := result.Scope
	scopeDigest, _ := contracts.Digest(scope)
	prepared, err := readPreparedAt(attempt, canonical, key, wanted)
	if err != nil {
		return ProposalReceipt{}, err
	}
	if confirmPublication {
		if err := syncDirectory(attempt); err != nil {
			return ProposalReceipt{}, storageError("cannot confirm candidate preparation durability", err)
		}
	}
	if planned != result || scopeDigest != result.ScopeSHA256 || scope.Launch != ref ||
		scope.EnrollmentSHA256 != wanted.EnrollmentSHA256 || scope.BaseRevision != wanted.BaseRevision ||
		scope.WorkspaceSHA256 != prepared.WorkspaceSHA256 || scope.BaseTree != prepared.Tree || scope.ParentRevision != prepared.Binding.ParentRevision ||
		!contracts.ValidProposalPath(scope.File) || !objectID(result.CandidateRevision) || !objectID(result.Tree) ||
		!contracts.IsDigest(result.OutputSHA256) || !contracts.IsDigest(scope.PreimageSHA256) {
		return ProposalReceipt{}, contracts.Reject(contracts.CodeConflict, "applied proposal differs from the prepared checkout")
	}
	if requireCurrent {
		current, err := inspect(ctx, prepared.Worktree, prepared.Binding)
		if err != nil || current.Candidate != result.CandidateRevision || current.Tree != result.Tree {
			return ProposalReceipt{}, contracts.WithCause(contracts.CodeConflict, "current candidate differs from the applied proposal", err)
		}
	} else {
		if err := inspectCandidateRepository(ctx, prepared.Worktree, prepared.Binding); err != nil {
			return ProposalReceipt{}, err
		}
		if err := verifyTree(ctx, prepared.Worktree, result.CandidateRevision); err != nil {
			return ProposalReceipt{}, err
		}
	}
	if err := verifyProposalCommit(ctx, prepared.Worktree, result); err != nil {
		return ProposalReceipt{}, err
	}
	return result, nil
}

// VerifyProposalPreimage checks the public task's immutable Git input. It
// reads the pinned starting commit independently of the working tree.
func VerifyProposalPreimage(ctx context.Context, prepared Result, name, expected string) error {
	if !contracts.ValidProposalPath(name) || !contracts.IsDigest(expected) {
		return contracts.Reject(contracts.CodeInvalid, "invalid approved proposal preimage")
	}
	return checkProposalFile(ctx, prepared.Worktree, prepared.Binding.startingRevision(), name, expected)
}

// VerifyEnrolledProposalPreimage checks the sealed input before candidate state
// exists. Applying a proposal also checks the exact prepared checkout.
func VerifyEnrolledProposalPreimage(ctx context.Context, e contracts.Enrollment, task contracts.PublicFileTask) error {
	_, err := ReadEnrolledProposalPreimage(ctx, e, task)
	return err
}

// ReadEnrolledProposalPreimage returns only the reviewed public blob from the pinned base.
func ReadEnrolledProposalPreimage(ctx context.Context, e contracts.Enrollment, task contracts.PublicFileTask) ([]byte, error) {
	if err := task.Validate(); err != nil {
		return nil, err
	}
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	source, err := sourceRepo(ctx, e.RepositoryPath, e.BaseRevision)
	if err != nil {
		return nil, err
	}
	return readProposalBlob(ctx, source.path, e.BaseRevision, task.File, task.PreimageSHA256)
}

// ReadAppliedProposalText reads the exact immutable blob of a verified proposal.
func ReadAppliedProposalText(ctx context.Context, root string, e contracts.Enrollment, receipt ProposalReceipt) (string, error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	retained, err := ReadAppliedProposal(ctx, root, e, receipt.Scope.Launch)
	if err != nil || retained != receipt {
		return "", contracts.WithCause(contracts.CodeConflict, "retained proposal differs from the requested text", err)
	}
	current, err := Inspect(ctx, root, e, receipt.Scope.Launch)
	if err != nil || current.Candidate != receipt.CandidateRevision || current.Tree != receipt.Tree {
		return "", contracts.WithCause(contracts.CodeConflict, "retained proposal snapshot changed", err)
	}
	raw, err := readProposalBlob(ctx, current.Worktree, receipt.CandidateRevision, receipt.Scope.File, receipt.OutputSHA256)
	return string(raw), err
}
