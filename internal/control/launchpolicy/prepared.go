package launchpolicy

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

// PreparedInputs identifies the fixed reviewed native fixture's profile and bundle.
type PreparedInputs struct {
	Config         string `json:"profile_config"`
	ContextRequest string `json:"context_request"`
	ProfileRoot    string `json:"profile_root"`
	SubjectBundle  string `json:"subject_bundle"`
}

type PreparedLaunch struct {
	Payload  *lima.PreparedPayload
	Manifest profiles.Manifest
}

func (f PreparedInputs) Open(ctx context.Context, request contracts.LaunchRequest) (*PreparedLaunch, error) {
	if request.Prepared == nil || f.Config == "" || f.ContextRequest == "" || f.ProfileRoot == "" || f.SubjectBundle == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "prepare the reviewed profile and synthetic subject before launch")
	}
	bundle, err := profiles.CompileFiles(ctx, f.Config, f.ContextRequest)
	if err != nil {
		return nil, err
	}
	manifest, files, err := profiles.Snapshot(f.ProfileRoot, bundle)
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
	model := request.NativeModel()
	layout := manifest.Layout
	options := layout.RequiredExecOptions
	if manifest.ModelRoute.Model != model || len(options) == 0 || options[len(options)-1] != model ||
		!lima.PreparedModelMatches(expected.ConfigSHA256, model) {
		return nil, contracts.Reject(contracts.CodeConflict, "compiled model differs from the authorized native model")
	}
	if model != contracts.CodexSmokeModel {
		layout.RequiredExecOptions = append([]string(nil), options...)
		layout.RequiredExecOptions[len(options)-1] = contracts.CodexSmokeModel
	}
	layoutSHA, err := contracts.Digest(layout)
	if err != nil {
		return nil, err
	}
	factoryScope := contracts.Scope{ProjectID: "factory-test", RepositoryID: "factory", SourceID: "fixture"}
	// The prepared manifest already binds the complete launch scope. The
	// immutable synthetic inputs are the same for separately reviewed scopes.
	if manifest.RoleSource.Scope != factoryScope ||
		layoutSHA != "741ee81c0bfc8a4128e0673351f2d2639d626f96a53dc3d0a1554e3ee753e74b" ||
		manifest.RoleSource.Revision != "45a4991b3f54321fe22a44c30318a93f73b1c2b92fcb6c7dc21b9461d5db8272" ||
		manifest.Role != "builder" || !lima.SupportsPreparedFixture(manifest.SubjectRevision, manifest.ProfileRevision) {
		return nil, contracts.Reject(contracts.CodeInvalid, "prepared worker accepts only the pinned synthetic profile")
	}
	if !filepath.IsAbs(f.SubjectBundle) {
		return nil, contracts.Reject(contracts.CodeInvalid, "synthetic subject bundle requires an absolute path")
	}
	input, err := os.OpenFile(f.SubjectBundle, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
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
	return &PreparedLaunch{Payload: payload, Manifest: manifest}, nil
}
