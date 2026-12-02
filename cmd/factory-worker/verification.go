package main

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
)

func prepareVerification(ctx context.Context, runner *lima.Runner, request contracts.LaunchRequest, root, enrollmentFile string) (policy.Facts, error) {
	if root == "" || enrollmentFile == "" {
		return policy.Facts{}, contracts.Reject(contracts.CodeInvalid, "fresh verification requires the prepared candidate and its enrollment")
	}
	var enrollment contracts.Enrollment
	if err := jsoninput.Load(enrollmentFile, &enrollment); err != nil {
		return policy.Facts{}, err
	}
	source, err := candidate.VerificationInputFor(ctx, root, enrollment, request, runner.PythonCheck)
	if err != nil {
		return policy.Facts{}, err
	}
	identity, err := runner.Identity(ctx)
	if err != nil {
		return policy.Facts{}, err
	}
	facts, err := launchpolicy.InspectVerificationFor(request, identity, time.Now().UTC(), runner.ExpectedCandidateCheckSHA256())
	if err != nil {
		return policy.Facts{}, err
	}
	runner.VerificationSource = source
	return facts, nil
}
