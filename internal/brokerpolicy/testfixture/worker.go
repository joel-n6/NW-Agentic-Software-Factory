// Package testfixture supplies disposable reviewed-worker journals for broker tests.
package testfixture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// Worker creates only a controller-owned empty journal. Start makes a typed,
// independently validated running receipt through the real supervisor.
type Worker struct {
	Service worker.Service
	Request contracts.LaunchRequest
	Binding worker.DispatchBinding
}

func Prepare(t testing.TB, launch contracts.LaunchRef, task *contracts.PublicTaskInput, issued, expires time.Time, selection *contracts.ProviderSelection) Worker {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("broker worker fixture requires a non-root controller")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := worker.JournalID(dir)
	if err != nil {
		t.Fatal(err)
	}
	pin := contracts.SHA256([]byte("disposable worker policy and prepared fixture"))
	request := contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Ref: launch, Kind: contracts.KindReviewedCodex, RunnerID: "fixture-runner", BootID: "fixture-boot",
		IssuedAt: issued, Deadline: expires, OutputLimit: 2048, PolicySHA256: pin, CredentialBroker: true,
		ProfileSHA256: lima.ReviewedNativeProfileSHA256(),
		Prepared:      &contracts.PreparedProfile{ManifestSHA256: pin, SubjectRevision: "fixture-base", ConfigSHA256: pin},
		PublicTask:    task, Provider: selection,
	}
	if task != nil {
		request.Kind = contracts.KindPublicTaskCodex
		request.ProfileSHA256 = lima.FundedPublicTaskNativeProfileSHA256()
	}
	in, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	service := worker.Service{Root: dir, Runner: running{}, Authorize: func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
		return &contracts.LaunchAuthorization{
			SchemaVersion: contracts.Version, Allowed: true, RequestSHA256: in.RequestDigest,
			PolicySHA256: pin, GrantSHA256: pin, FactsSHA256: pin, DecisionSHA256: pin,
		}, nil
	}}
	return Worker{Service: service, Request: request, Binding: worker.DispatchBinding{
		StateRoot: dir, JournalSHA256: id, RequestSHA256: in.RequestDigest,
	}}
}

func (worker Worker) Start(t testing.TB) {
	t.Helper()
	if receipt, err := worker.Service.Start(t.Context(), worker.Request); err != nil || receipt.State != contracts.LaunchRunning {
		t.Fatalf("test worker did not reach running: %s, %v", receipt.State, err)
	}
}

type running struct{}

func (running) Start(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	request := in.Request
	now := time.Now().UTC()
	return contracts.RunnerObservation{
		Ref: request.Ref, RequestDigest: in.RequestDigest, RunnerID: request.RunnerID,
		BootID: request.BootID, UnitName: in.UnitName, State: contracts.LaunchRunning, InvocationID: "test-invocation",
		ObservedAt: now, HeartbeatAt: &now,
		Native: &contracts.NativeObservation{
			ProfileSHA256: request.ProfileSHA256, CompanionUnit: in.CompanionUnit(), CompanionInvocationID: "test-companion",
			Prepared: request.Prepared, FilesVerified: true,
		},
		Output: contracts.OutputSummary{Status: contracts.OutputUnknown},
	}, nil
}

func (r running) Observe(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return r.Start(ctx, in)
}

func (running) Stop(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return contracts.RunnerObservation{}, errors.New("synthetic stop reply lost")
}

// ClampBody creates the exact public fixture projection used by the broker.
func ClampBody(t testing.TB) []byte {
	t.Helper()
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(map[string]any{
		"model": contracts.CodexSmokeModel, "stream": true, "store": false,
		"service_tier": "default", "max_output_tokens": contracts.ReviewedOutputTokenLimit,
		"tools": []string{}, "tool_choice": "none", "parallel_tool_calls": false,
		"input": []any{map[string]any{"type": "message", "role": "user", "content": []any{
			map[string]string{"type": "input_text", "text": contracts.ReviewedClampPrompt},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSuffix(canonical.Bytes(), []byte{'\n'})
}
