package main

import (
	"context"
	"encoding/json"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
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
	launch, err := (launchpolicy.PreparedInputs{Config: f.config, ContextRequest: f.request,
		ProfileRoot: f.root, SubjectBundle: f.subjectBundle}).Open(ctx, request)
	if err != nil {
		return nil, err
	}
	return &preparedLaunch{payload: launch.Payload, manifest: launch.Manifest}, nil
}

type preparedClaudeReview struct {
	payload  *lima.PreparedClaudeReviewer
	manifest profiles.Manifest
}

func (f preparationFlags) prepareClaudeReview(ctx context.Context, request contracts.LaunchRequest) (*preparedClaudeReview, error) {
	if f.config == "" || f.request == "" || f.root == "" || f.subjectBundle != "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "Claude review requires its profile config, context request and private profile root without a subject bundle")
	}
	bundle, err := profiles.CompileFiles(ctx, f.config, f.request)
	if err != nil {
		return nil, err
	}
	manifest, files, err := profiles.Snapshot(f.root, bundle)
	if err != nil {
		return nil, err
	}
	binding, err := manifest.ClaudeReviewBinding()
	if err != nil {
		return nil, err
	}
	canonical := manifest
	canonical.Digest = ""
	data, err := json.Marshal(canonical)
	if err != nil {
		return nil, err
	}
	payload := &lima.PreparedClaudeReviewer{ManifestJSON: string(data), Binding: binding, Files: files}
	if err := payload.Validate(request); err != nil {
		return nil, err
	}
	return &preparedClaudeReview{payload: payload, manifest: manifest}, nil
}

func (f preparationFlags) inspectClaudeReview(ctx context.Context, runner *lima.Runner, request contracts.LaunchRequest) (any, error) {
	prepared, err := f.prepareClaudeReview(ctx, request)
	if err != nil {
		return nil, err
	}
	identity, err := runner.Identity(ctx)
	if err != nil {
		return nil, err
	}
	if identity.RunnerID != request.RunnerID || identity.BootID != request.BootID || identity.NativeProfileSHA256 != request.ProfileSHA256 {
		return nil, contracts.Reject(contracts.CodeConflict, "live reviewer identity differs from the launch")
	}
	invocation, err := request.Invocation()
	if err != nil {
		return nil, err
	}
	return struct {
		RequestSHA256 string            `json:"request_sha256"`
		Identity      lima.Identity     `json:"identity"`
		Manifest      profiles.Manifest `json:"manifest"`
	}{invocation.RequestDigest, identity, prepared.manifest}, nil
}
