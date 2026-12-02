package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/profiles"
)

type preparationFlags struct {
	config, request, root, subjectBundle string
}

func (f preparationFlags) present() bool {
	return f.config != "" || f.request != "" || f.root != "" || f.subjectBundle != ""
}

type preparedLaunch struct {
	payload  *lima.PreparedPayload
	manifest profiles.Manifest
}

func (f preparationFlags) prepare(ctx context.Context, request contracts.LaunchRequest) (*preparedLaunch, error) {
	if request.Prepared == nil && !f.present() {
		return nil, nil
	}
	if request.Prepared == nil || f.config == "" || f.request == "" || f.root == "" || f.subjectBundle == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "prepare the reviewed profile and synthetic subject before launch")
	}
	bundle, err := profiles.CompileFiles(ctx, f.config, f.request)
	if err != nil {
		return nil, err
	}
	manifest, files, err := profiles.Snapshot(f.root, bundle)
	if err != nil {
		return nil, err
	}
	if manifest.PolicySHA256 == policy.Digest() || request.PolicySHA256 != "" {
		if manifest.PolicySHA256 != policy.Digest() || request.PolicySHA256 != manifest.PolicySHA256 {
			return nil, contracts.Reject(contracts.CodeConflict, "prepared manifest requires the selected managed policy")
		}
	}
	expected := contracts.PreparedProfile{
		ManifestSHA256: manifest.Digest, SubjectRevision: manifest.SubjectRevision,
		ConfigSHA256: contracts.SHA256([]byte(files["config.toml"])),
	}
	if manifest.Launch != request.Ref || expected != *request.Prepared {
		return nil, contracts.Reject(contracts.CodeConflict, "reviewed profile does not match the requested launch and base")
	}
	layoutSHA, err := contracts.Digest(manifest.Layout)
	if err != nil {
		return nil, err
	}
	fixtureScope := contracts.Scope{ProjectID: "project-test", RepositoryID: "project", SourceID: "fixture"}
	factoryScope := contracts.Scope{ProjectID: "factory-test", RepositoryID: "factory", SourceID: "fixture"}
	if manifest.Launch.Scope != fixtureScope || manifest.RoleSource.Scope != factoryScope ||
		layoutSHA != "741ee81c0bfc8a4128e0673351f2d2639d626f96a53dc3d0a1554e3ee753e74b" ||
		manifest.RoleSource.Revision != "45a4991b3f54321fe22a44c30318a93f73b1c2b92fcb6c7dc21b9461d5db8272" ||
		manifest.Role != "builder" || !lima.SupportsPreparedFixture(manifest.SubjectRevision, manifest.ProfileRevision) {
		return nil, contracts.Reject(contracts.CodeInvalid, "prepared worker accepts only the pinned synthetic profile")
	}
	if !filepath.IsAbs(f.subjectBundle) {
		return nil, contracts.Reject(contracts.CodeInvalid, "synthetic subject bundle requires an absolute path")
	}
	input, err := os.OpenFile(f.subjectBundle, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, contracts.WithCause(contracts.CodeInvalid, "cannot open the synthetic subject bundle", err)
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > lima.MaxFixtureGitBundle {
		return nil, contracts.WithCause(contracts.CodeInvalid, "synthetic subject bundle is not a bounded regular file", err)
	}
	gitBundle, err := io.ReadAll(io.LimitReader(input, lima.MaxFixtureGitBundle+1))
	if err != nil || len(gitBundle) == 0 || len(gitBundle) > lima.MaxFixtureGitBundle {
		return nil, contracts.WithCause(contracts.CodeInvalid, "cannot read the bounded synthetic subject bundle", err)
	}
	payload := &lima.PreparedPayload{Binding: expected, Files: files, GitBundle: gitBundle}
	if err := payload.Validate(request.Prepared); err != nil {
		return nil, err
	}
	return &preparedLaunch{payload: payload, manifest: manifest}, nil
}
