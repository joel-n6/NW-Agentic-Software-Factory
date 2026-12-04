package candidate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const maxRepositoryBytes = 64 << 20

type repository struct {
	path, format string
}

func supportedFormat(format string) bool { return format == "sha1" || format == "sha256" }

func sourceRepo(ctx context.Context, path, base string) (repository, error) {
	if !objectID(base) {
		return repository{}, contracts.Reject(contracts.CodeInvalid, "candidate source requires an absolute path and full commit object ID")
	}
	canonical, err := gitWorktreeRoot(ctx, path)
	if err != nil {
		return repository{}, err
	}
	actual, err := gitText(ctx, canonical, "rev-parse", "--verify", "--end-of-options", base+"^{commit}")
	if err != nil || actual != base {
		return repository{}, contracts.WithCause(contracts.CodeInvalid, "enrolled base must resolve to the full exact commit ID", err)
	}
	repo, err := gitRepoIdentity(ctx, canonical)
	if err != nil {
		return repository{}, err
	}
	if err := verifyTree(ctx, canonical, base); err != nil {
		return repository{}, err
	}
	return repo, nil
}

func gitWorktreeRoot(ctx context.Context, path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", contracts.Reject(contracts.CodeInvalid, "candidate source requires an absolute path and full commit object ID")
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", contracts.WithCause(contracts.CodeInvalid, "candidate source is unavailable", err)
	}
	top, err := gitText(ctx, canonical, "rev-parse", "--show-toplevel")
	if err != nil || top != canonical {
		return "", contracts.WithCause(contracts.CodeInvalid, "candidate source must name a Git worktree root", err)
	}
	return canonical, nil
}

func gitRepoIdentity(ctx context.Context, canonical string) (repository, error) {
	format, err := gitText(ctx, canonical, "rev-parse", "--show-object-format")
	if err != nil || !supportedFormat(format) {
		return repository{}, contracts.WithCause(contracts.CodeInvalid, "candidate requires a SHA-1 or SHA-256 Git repository", err)
	}
	return repository{canonical, format}, nil
}

func verifyCommitSize(ctx context.Context, repo, revision string, limit int64) error {
	var metadata bytes.Buffer
	err := runGit(ctx, repo, strings.NewReader(revision+"\n"), &boundedWriter{target: &metadata, remaining: 4096},
		"cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	fields := strings.Fields(metadata.String())
	if err != nil || len(fields) != 3 || fields[0] != revision || fields[1] != "commit" {
		return contracts.WithCause(contracts.CodeInvalid, "merge must identify the exact commit object", err)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size <= 0 || size > limit {
		return contracts.WithCause(contracts.CodeInvalid, "merge commit exceeds its size limit or has invalid size metadata", err)
	}
	return nil
}

func materialize(ctx context.Context, source repository, attempt *os.Root, worktree, base string) error {
	if err := attempt.Mkdir("repo", 0o700); err != nil {
		return storageError("cannot create private candidate checkout", err)
	}
	if _, err := gitText(ctx, worktree, "init", "--quiet", "--template=", "--object-format="+source.format); err != nil {
		return storageError("cannot initialize candidate Git metadata", err)
	}
	pack, err := attempt.OpenFile("base.pack", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return storageError("cannot stage candidate Git objects", err)
	}
	defer pack.Close()
	defer attempt.Remove("base.pack")
	limited := &boundedWriter{target: pack, remaining: maxRepositoryBytes}
	if err := runGit(ctx, source.path, strings.NewReader(base+"\n"), limited, "pack-objects", "--stdout", "--revs"); err != nil {
		return storageError("cannot copy the enrolled base history within the fixture limit", err)
	}
	if _, err := pack.Seek(0, io.SeekStart); err != nil {
		return storageError("cannot rewind the staged Git objects", err)
	}
	if err := runGit(ctx, worktree, pack, io.Discard, "index-pack", "--stdin", "--strict"); err != nil {
		return storageError("cannot import independent candidate Git objects", err)
	}
	if _, err := gitText(ctx, worktree, "checkout", "--quiet", "--detach", base); err != nil {
		return storageError("cannot check out the enrolled base", err)
	}
	return nil
}

func inspect(ctx context.Context, worktree string, b binding) (Result, error) {
	return inspectWithStatus(ctx, worktree, b, "")
}

func inspectCandidateRepository(ctx context.Context, worktree string, b binding) error {
	metadata := filepath.Join(worktree, ".git")
	canonical, err := filepath.EvalSymlinks(worktree)
	if err != nil || canonical != worktree {
		return contracts.WithCause(contracts.CodeConflict, "candidate checkout path changed", err)
	}
	for _, path := range []string{metadata, filepath.Join(metadata, "objects")} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return contracts.WithCause(contracts.CodeConflict, "candidate must retain its independent Git directory and objects", err)
		}
	}
	for _, item := range []string{"objects/info/alternates", "objects/info/http-alternates"} {
		if _, err := os.Lstat(filepath.Join(metadata, item)); !errors.Is(err, fs.ErrNotExist) {
			return contracts.Reject(contracts.CodeConflict, "candidate Git objects must remain independent")
		}
	}
	common, err := gitText(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || common != metadata {
		return contracts.WithCause(contracts.CodeConflict, "candidate Git common directory changed", err)
	}
	top, err := gitText(ctx, worktree, "rev-parse", "--show-toplevel")
	if err != nil || top != worktree {
		return contracts.WithCause(contracts.CodeConflict, "candidate worktree root changed", err)
	}
	format, err := gitText(ctx, worktree, "rev-parse", "--show-object-format")
	if err != nil || format != b.ObjectFormat {
		return contracts.WithCause(contracts.CodeConflict, "candidate Git object format changed", err)
	}
	remote, err := gitText(ctx, worktree, "remote")
	if err != nil || remote != "" {
		return contracts.WithCause(contracts.CodeConflict, "candidate must have no installed Git remotes", err)
	}
	return nil
}

func inspectWithStatus(ctx context.Context, worktree string, b binding, wantStatus string) (Result, error) {
	if err := inspectCandidateRepository(ctx, worktree, b); err != nil {
		return Result{}, err
	}
	revision, err := gitText(ctx, worktree, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || !objectID(revision) {
		return Result{}, storageError("candidate commit is unavailable", err)
	}
	if _, err := gitText(ctx, worktree, "merge-base", "--is-ancestor", b.BaseRevision, revision); err != nil {
		return Result{}, contracts.WithCause(contracts.CodeConflict, "candidate commit does not descend from the enrolled base", err)
	}
	if err := verifyTree(ctx, worktree, revision); err != nil {
		return Result{}, err
	}
	dirty, err := gitOutput(ctx, worktree, 64<<10, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil || string(dirty) != wantStatus {
		return Result{}, contracts.WithCause(contracts.CodeConflict, "candidate checkout has unexpected staged or working tree changes", err)
	}
	tree, err := gitText(ctx, worktree, "rev-parse", "--verify", revision+"^{tree}")
	if err != nil || !objectID(tree) {
		return Result{}, storageError("candidate tree is unavailable", err)
	}
	if head, err := gitText(ctx, worktree, "rev-parse", "--verify", "HEAD^{commit}"); err != nil || head != revision {
		return Result{}, contracts.WithCause(contracts.CodeConflict, "candidate head changed during verification", err)
	}
	return resultAt(worktree, b, revision, tree), nil
}

func verifyTree(ctx context.Context, repo, revision string) error {
	tree, err := gitOutput(ctx, repo, 2<<20, "ls-tree", "-r", "-l", "-z", revision)
	if err != nil {
		return storageError("cannot read candidate tree within the fixture limit", err)
	}
	var bytesTotal int64
	for len(tree) > 0 {
		row, rest, ok := bytes.Cut(tree, []byte{0})
		if !ok {
			return storageError("Git returned an incomplete candidate tree", nil)
		}
		tree = rest
		meta, _, ok := bytes.Cut(row, []byte{'\t'})
		fields := strings.Fields(string(meta))
		if !ok || len(fields) != 4 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
			return contracts.Reject(contracts.CodeInvalid, "local candidate fixture supports regular files only")
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || size < 0 || size > maxRepositoryBytes-bytesTotal {
			return contracts.Reject(contracts.CodeInvalid, "candidate checkout exceeds its 64 MiB fixture limit")
		}
		bytesTotal += size
	}
	return nil
}

func objectID(id string) bool {
	if id == "" || len(id) > 256 {
		return false
	}
	for _, ch := range id {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func gitText(ctx context.Context, directory string, args ...string) (string, error) {
	out, err := gitOutput(ctx, directory, 4096, args...)
	return strings.TrimSuffix(string(out), "\n"), err
}

func gitOutput(ctx context.Context, directory string, limit int64, args ...string) ([]byte, error) {
	var output bytes.Buffer
	err := runGit(ctx, directory, nil, &boundedWriter{target: &output, remaining: limit}, args...)
	return output.Bytes(), err
}

func runGit(ctx context.Context, directory string, stdin io.Reader, stdout io.Writer, args ...string) error {
	return runGitConfigured(ctx, directory, stdin, stdout, nil, args...)
}

// An installed publisher restores the same object database it will send.
// Use the trusted host Git for those reads as well as the network transfer.
type installedGitKey struct{}

type installedGitOptions struct {
	cancelProcessGroup bool
}

func runGitConfigured(ctx context.Context, directory string, stdin io.Reader, stdout io.Writer, env []string, args ...string) error {
	command := append([]string{"--no-replace-objects", "--literal-pathspecs",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "maintenance.auto=false"}, args...)
	binary, path := "git", os.Getenv("PATH")
	options, installed := ctx.Value(installedGitKey{}).(installedGitOptions)
	if installed {
		binary, path = "/usr/bin/git", "/usr/bin:/bin"
	}
	cmd := exec.CommandContext(ctx, binary, command...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.WaitDelay = directory, stdin, stdout, time.Second
	cancelGroup, _ := ctx.Value(gitProcessGroupKey{}).(bool)
	cancelGroup = cancelGroup || options.cancelProcessGroup
	if cancelGroup {
		cancelGitProcessGroup(cmd)
	}
	cmd.Env = []string{"PATH=" + path, "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL="}
	cmd.Env = append(cmd.Env, env...)
	err := cmd.Run()
	if err != nil && cancelGroup {
		// A Git leader can exit while its child still owns an I/O pipe.
		// WaitDelay closes the pipe, but only the group's cancel stops the child.
		if cmd.Process != nil {
			_ = cmd.Cancel()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return err
}

type gitProcessGroupKey struct{}

func cancelGitProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// Git bundle unbundle can start a separate index-pack process.
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

type boundedWriter struct {
	target    io.Writer
	remaining int64
}

func (w *boundedWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		return 0, errors.New("Git output exceeded the fixture limit")
	}
	n, err := w.target.Write(data)
	w.remaining -= int64(n)
	return n, err
}
