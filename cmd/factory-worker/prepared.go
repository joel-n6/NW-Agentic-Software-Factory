package main

import (
	"context"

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
