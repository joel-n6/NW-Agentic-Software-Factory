// Package fixture creates synthetic targets for the credential-free development loop.
package fixture

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const DefaultPort = 7233

type Target struct {
	Repository string `json:"repository"`
	Enrollment string `json:"enrollment"`
	Manifest   string `json:"manifest"`
	Receipt    string `json:"receipt"`
}

type Pair struct {
	Repositories [2]Target `json:"repositories"`
}

type Options struct {
	Directory, ObjectFormat, ProjectMode string
	Port                                 int
}

func Create(ctx context.Context, opts Options) (Pair, error) {
	if !filepath.IsAbs(opts.Directory) {
		return Pair{}, fmt.Errorf("fixture directory must be absolute")
	}
	if opts.ProjectMode != "shared" && opts.ProjectMode != "separate" {
		return Pair{}, fmt.Errorf("project mode must be shared or separate")
	}
	if opts.Port < 1 || opts.Port > 65535 {
		return Pair{}, fmt.Errorf("Temporal port must be between 1 and 65535")
	}
	if opts.ObjectFormat == "" {
		opts.ObjectFormat = "sha256"
		if format, err := git(ctx, "", "rev-parse", "--show-object-format"); err == nil {
			opts.ObjectFormat = format
		}
	}
	if opts.ObjectFormat != "sha1" && opts.ObjectFormat != "sha256" {
		return Pair{}, fmt.Errorf("Git object format must be sha1 or sha256")
	}

	dir, err := prepareDirectory(ctx, opts.Directory)
	if err != nil {
		return Pair{}, err
	}
	evidence := filepath.Join(dir, "evidence")
	if err := os.Mkdir(evidence, 0o700); err != nil {
		return Pair{}, fmt.Errorf("create fixture evidence directory: %w", err)
	}
	issued := time.Now().UTC().Truncate(time.Second)
	address := "127.0.0.1:" + strconv.Itoa(opts.Port)
	var pair Pair
	for i, name := range []string{"a", "b"} {
		target := Target{
			Repository: filepath.Join(dir, "repo-"+name),
			Enrollment: filepath.Join(dir, "enrollment-"+name+".json"),
			Manifest:   filepath.Join(dir, "manifest-"+name+".json"),
			Receipt:    filepath.Join(dir, "receipt-"+name+".json"),
		}
		rev, err := createRepository(ctx, target.Repository, opts.ObjectFormat)
		if err != nil {
			return Pair{}, err
		}
		projectID := "fixture-project"
		if opts.ProjectMode == "separate" {
			projectID += "-" + name
		}
		var entropy [16]byte
		if _, err := rand.Read(entropy[:]); err != nil {
			return Pair{}, fmt.Errorf("generate fixture epoch: %w", err)
		}
		epoch := hex.EncodeToString(entropy[:])
		scope := contracts.Scope{ProjectID: projectID, RepositoryID: "repo-" + name, SourceID: "source-" + name}
		enrollment := contracts.Enrollment{
			SchemaVersion: contracts.Version, Scope: scope, EpochID: epoch,
			IssuedAt: issued, ExpiresAt: issued.Add(contracts.MaxEpoch),
			RepositoryPath: target.Repository, BaseRevision: rev, TemporalAddress: address,
			Namespace: "default", TaskQueue: contracts.ExpectedTaskQueue(evidence), EvidenceRoot: evidence,
		}
		manifest := contracts.Manifest{
			SchemaVersion: contracts.Version, Scope: scope, EpochID: epoch,
			TaskID: "task-1", SubmissionID: "submission-1", IssuedAt: issued,
			BaseRevision: rev, Message: "Synthetic fixture result", DelaySeconds: 10,
		}
		if err := writeJSON(target.Enrollment, enrollment); err != nil {
			return Pair{}, err
		}
		if err := writeJSON(target.Manifest, manifest); err != nil {
			return Pair{}, err
		}
		pair.Repositories[i] = target
	}
	return pair, nil
}

func prepareDirectory(ctx context.Context, path string) (string, error) {
	path = filepath.Clean(path)
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", fmt.Errorf("resolve fixture parent: %w", err)
	}
	path = filepath.Join(parent, filepath.Base(path))
	if path == parent {
		return "", fmt.Errorf("fixture directory must be a dedicated directory")
	}
	if _, err := git(ctx, parent, "rev-parse", "--git-dir"); err == nil {
		return "", fmt.Errorf("fixture directory must be outside existing Git repositories")
	} else if ctx.Err() != nil {
		return "", ctx.Err()
	}

	if err := os.Mkdir(path, 0o700); err != nil && !os.IsExist(err) {
		return "", fmt.Errorf("create fixture directory: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("inspect fixture directory: %w", err)
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("fixture path must be a private directory and cannot be a symlink")
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", fmt.Errorf("read fixture directory: %w", err)
	}
	if len(entries) != 0 {
		return "", fmt.Errorf("fixture directory must be empty")
	}
	return path, nil
}

func createRepository(ctx context.Context, dir, objectFormat string) (string, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("create fixture repository: %w", err)
	}
	if _, err := git(ctx, dir, "init", "--template=", "--initial-branch=main", "--object-format="+objectFormat); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Disposable factory fixture\n"), 0o600); err != nil {
		return "", fmt.Errorf("write fixture content: %w", err)
	}
	if _, err := git(ctx, dir, "add", "--", "README.md"); err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, "commit", "--no-gpg-sign", "-m", "Seed fixture"); err != nil {
		return "", err
	}
	return git(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "GIT_") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Factory Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Factory Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
		"GIT_AUTHOR_DATE=2025-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2025-01-01T00:00:00Z",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func writeJSON(filename string, value any) error {
	f, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create fixture JSON: %w", err)
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(value)
	closeErr := f.Close()
	if err != nil {
		return fmt.Errorf("write fixture JSON: %w", err)
	}
	return closeErr
}
