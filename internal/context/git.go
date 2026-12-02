package context

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const gitTimeout = 5 * time.Second

type gitReader struct {
	path  string
	found bool
}

// VerifySubjectRevision resolves the enrolled launch target even when no
// optional context or project skills have required opening its repository.
func VerifySubjectRevision(ctx context.Context, cfg Config) (string, error) {
	for _, pin := range cfg.Repositories {
		if pin.Scope != cfg.Subject {
			continue
		}
		if err := validatePin(pin); err != nil {
			return "", err
		}
		reader, err := openGit(ctx, pin)
		if err != nil {
			return "", err
		}
		if reader.found {
			return pin.Revision, nil
		}
		return "", contracts.Reject(contracts.CodeInvalid, "launch subject commit is unavailable")
	}
	return "", contracts.Reject(contracts.CodeInvalid, "launch subject has no enrolled repository")
}

func openGit(ctx context.Context, pin Pin) (gitReader, error) {
	repo, err := filepath.EvalSymlinks(pin.RepositoryPath)
	if errors.Is(err, os.ErrNotExist) {
		return gitReader{}, nil
	}
	if err != nil {
		return gitReader{}, contracts.WithCause(contracts.CodeInvalid, "cannot resolve configured repository path", err)
	}
	root, err := git(ctx, repo, 4096, "rev-parse", "--show-toplevel")
	if err != nil || trimGitLine(root) != repo {
		return gitReader{}, contracts.WithCause(contracts.CodeInvalid, "configured repository path must be a Git worktree root", err)
	}
	revision, err := git(ctx, repo, 1024, "rev-parse", "--verify", "--end-of-options", pin.Revision+"^{commit}")
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return gitReader{}, nil
	}
	if err != nil {
		return gitReader{}, contracts.WithCause(contracts.CodeUnknown, "cannot verify configured Git revision", err)
	}
	if trimGitLine(revision) != pin.Revision {
		return gitReader{}, contracts.Reject(contracts.CodeInvalid, "configured Git revision must be the full, exact commit object ID")
	}
	return gitReader{path: repo, found: true}, nil
}

func (g gitReader) read(ctx context.Context, pin Pin, path string) ([]byte, string, *Citation, error) {
	if !g.found {
		return nil, Missing, nil, nil
	}
	tree, err := git(ctx, g.path, 4096, "ls-tree", "-z", "-l", "--full-tree", pin.Revision, "--", path)
	if err != nil {
		return nil, "", nil, contracts.WithCause(contracts.CodeUnknown, "cannot read pinned Git tree", err)
	}
	if len(tree) == 0 {
		return nil, Missing, nil, nil
	}
	meta, entry, ok := bytes.Cut(tree, []byte{'\t'})
	fields := strings.Fields(string(meta))
	if !ok || len(fields) != 4 || string(entry) != path+"\x00" {
		return nil, "", nil, contracts.Reject(contracts.CodeUnknown, "Git returned an unexpected tree entry")
	}
	if fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
		return nil, Denied, nil, nil
	}
	size, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || size < 0 {
		return nil, "", nil, contracts.WithCause(contracts.CodeUnknown, "cannot determine Git blob size", err)
	}
	if size > MaxBlobBytes {
		return nil, BudgetExceeded, nil, nil
	}
	content, err := git(ctx, g.path, MaxBlobBytes, "cat-file", "blob", fields[2])
	if err != nil || int64(len(content)) != size {
		return nil, "", nil, contracts.WithCause(contracts.CodeUnknown, "cannot read exact Git blob", err)
	}
	if !utf8.Valid(content) || bytes.ContainsRune(content, '\x00') {
		return nil, Denied, nil, nil
	}
	citation := Citation{
		Scope: pin.Scope, Revision: pin.Revision, Path: path,
		ObjectID: fields[2], SHA256: contracts.SHA256(content),
	}
	return content, Available, &citation, nil
}

var errOutputLimit = errors.New("Git output exceeded the byte limit")

type boundedOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.buffer.Len()+len(p) > b.limit {
		return 0, errOutputLimit
	}
	return b.buffer.Write(p)
}

func git(ctx context.Context, repo string, maxOutput int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	args = append([]string{"--no-replace-objects", "--literal-pathspecs", "-C", repo}, args...)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.WaitDelay = time.Second
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GIT_") {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	out := boundedOutput{limit: maxOutput}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("git %s: %w", args[4], ctx.Err())
		}
		return nil, fmt.Errorf("git %s: %w", args[4], err)
	}
	return out.buffer.Bytes(), nil
}

func trimGitLine(line []byte) string {
	return strings.TrimSuffix(string(line), "\n")
}
