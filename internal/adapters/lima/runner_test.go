package lima

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

const invocationID = "0123456789abcdef0123456789abcdef"

func TestCandidateVerifierJudgesObservedNumbers(t *testing.T) {
	if !matchesCandidateCheck([]byte("[0,0,37,99,100,100]\n")) {
		t.Fatal("the expected observations were denied")
	}
	for _, output := range []string{
		"[0,0,37,99,99,99]", "[null,0,37,99,100,100]", "candidate check: passed", "[0,0,37,99,100,100] []",
	} {
		if matchesCandidateCheck([]byte(output)) {
			t.Fatalf("incorrect or ambiguous observation was accepted: %q", output)
		}
	}
}

func TestEffectiveProfileReadbackRejectsMalformedWireAndRoute(t *testing.T) {
	data := base64.StdEncoding.EncodeToString([]byte(`{"route":{"authority":"loopback"}}`))
	duplicate := base64.StdEncoding.EncodeToString([]byte(`{"route":{"authority":"host-gateway","authority":"loopback"}}`))
	for _, check := range []struct {
		name    string
		values  map[string]string
		gateway bool
		valid   bool
	}{
		{"loopback", map[string]string{"prepared_inventory_0": data}, false, true},
		{"crossed route", map[string]string{"prepared_inventory_0": data}, true, false},
		{"sparse chunks", map[string]string{"prepared_inventory_1": data}, false, false},
		{"excess chunk", map[string]string{"prepared_inventory_0": data, "prepared_inventory_8": data}, false, false},
		{"ambiguous authority", map[string]string{"prepared_inventory_0": duplicate}, false, false},
		{"bad encoding", map[string]string{"prepared_inventory_0": "!"}, false, false},
	} {
		t.Run(check.name, func(t *testing.T) {
			readback, err := nativeReadback(check.values, check.gateway)
			if (err == nil && readback != nil) != check.valid {
				t.Fatalf("unexpected readback acceptance: %#v, %v", readback, err)
			}
		})
	}
}

func launchFixture(t *testing.T) contracts.LaunchInvocation {
	t.Helper()
	now := time.Now().UTC()
	r := contracts.LaunchRequest{
		SchemaVersion: contracts.Version,
		Ref: contracts.LaunchRef{
			Scope:  contracts.Scope{ProjectID: "factory", RepositoryID: "repo-a", SourceID: "fixture"},
			Run:    contracts.RunRef{WorkflowID: "worker-fixture", RunID: "run-1"},
			StepID: "smoke", AttemptID: "attempt-1", LaunchID: "launch-1",
		},
		Kind: contracts.KindFixture, RunnerID: "fixture-runner", BootID: "c28ba92d-333c-4645-97b2-25ff2403b14c",
		IssuedAt: now.Add(-time.Second), Deadline: now.Add(time.Minute), OutputLimit: 8, FixtureSeconds: 1,
	}
	in, err := r.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func exitResponse(in contracts.LaunchInvocation) map[string]string {
	return map[string]string{
		"boot_id": in.Request.BootID, "unit_name": in.UnitName, "request_digest": in.RequestDigest,
		"state": "exited", "invocation_id": invocationID, "exit_code": "17",
		"unit_absent": "true", "cgroup_absent": "true", "start_fenced": "true", "output": "captured",
		"stdout_bytes": "5", "stderr_bytes": "3", "truncated": "true",
		"stdout_sha256": contracts.SHA256([]byte("hello")), "stderr_sha256": contracts.SHA256([]byte("err")),
	}
}

func TestStartRejectsReplacementBeforeAnyLimaProbe(t *testing.T) {
	in := launchFixture(t)
	home := t.TempDir()
	replacement := filepath.Join(home, "limactl")
	if err := os.WriteFile(replacement, []byte("#!/bin/sh\nprintf invoked > probe.log\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	digest, err := executableDigest(replacement)
	if err != nil {
		t.Fatal(err)
	}
	// The transport was measured after replacement. Even --version would run it.
	transport := transport{path: replacement, home: home, id: "lima-" + digest[:32], binaryDigest: digest}
	_, err = transport.operation(t.Context(), "start", in)
	var conflict *contracts.Error
	if !errors.As(err, &conflict) || conflict.Code != contracts.CodeConflict {
		t.Fatalf("expected runner binding conflict, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "probe.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replacement was used for a probe or marker could not be checked: %v", err)
	}
}

func TestObservationBindsExactLaunchAndRetainedCapture(t *testing.T) {
	in := launchFixture(t)
	values := exitResponse(in)
	o, err := observation(in, values, time.Now().UTC())
	if err != nil || o.Validate(in) != nil {
		t.Fatalf("valid response rejected: %+v %v", o, err)
	}
	if o.State != contracts.LaunchExited || o.InvocationID != invocationID || o.ExitCode == nil || *o.ExitCode != 17 || !o.StopProof.Complete() {
		t.Fatalf("terminal evidence was lost: %+v", o)
	}
	out := o.Output
	if out.Status != contracts.OutputCaptured || out.StdoutBytes != 5 || out.StderrBytes != 3 || !out.Truncated ||
		out.StdoutSHA256 != contracts.SHA256([]byte("hello")) || out.StderrSHA256 != contracts.SHA256([]byte("err")) {
		t.Fatalf("retained output was not preserved: %+v", out)
	}
}

func TestObservationRejectsForeignAndMalformedEvidence(t *testing.T) {
	in := launchFixture(t)
	for _, tc := range []struct{ name, field, value string }{
		{"foreign boot", "boot_id", "00000000-0000-0000-0000-000000000000"},
		{"foreign unit", "unit_name", "factory-" + strings.Repeat("a", 64) + ".service"},
		{"foreign request", "request_digest", strings.Repeat("a", 64)},
		{"invalid invocation", "invocation_id", "unrelated-id"},
		{"missing exit invocation", "invocation_id", ""},
		{"invalid exit status", "exit_code", "256"},
		{"combined output limit", "stderr_bytes", "4"},
		{"invalid stderr digest", "stderr_sha256", "digest"},
		{"invalid truncation flag", "truncated", "1"},
		{"invalid output status", "output", "finished"},
		{"missing output status", "output", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := exitResponse(in)
			values[tc.field] = tc.value
			if _, err := observation(in, values, time.Now().UTC()); err == nil {
				t.Fatal("accepted malformed or foreign lifecycle evidence")
			}
		})
	}
}

func TestObservationRequiresCompleteStopProof(t *testing.T) {
	in := launchFixture(t)
	for _, field := range []string{"unit_absent", "cgroup_absent", "start_fenced"} {
		t.Run(field, func(t *testing.T) {
			values := exitResponse(in)
			delete(values, field)
			o, err := observation(in, values, time.Now().UTC())
			if err != nil || o.State != contracts.LaunchExited || o.StopProof.Complete() {
				t.Fatalf("exit without proof must remain an unproven exit: %+v %v", o, err)
			}
			values["state"] = "stopped"
			if _, err := observation(in, values, time.Now().UTC()); err == nil {
				t.Fatal("accepted stopped without complete proof")
			}
		})
	}
}

func TestCandidateObservationRequiresCleanedWorkspaceAndExactResult(t *testing.T) {
	request := launchFixture(t).Request
	request.Kind = contracts.KindCandidateEdit
	request.OutputLimit = 4096
	request.Candidate = &contracts.CandidateBinding{
		EnrollmentSHA256: contracts.SHA256([]byte("enrollment")), BaseRevision: "fixture-object-id",
		WorkspaceSHA256: contracts.SHA256([]byte("workspace")),
	}
	in, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	values := exitResponse(in)
	values["exit_code"] = "0"
	values["candidate_workspace_absent"] = "true"
	values["candidate_result_sha256"] = contracts.SHA256([]byte(contracts.CandidateFixtureResult))
	values["candidate_result_base64"] = base64.StdEncoding.EncodeToString([]byte(contracts.CandidateFixtureResult))
	o, err := observation(in, values, time.Now().UTC())
	if err != nil || !o.StopProof.Complete() || o.Candidate == nil || !o.Candidate.WorkspaceAbsent || string(o.Candidate.Result) != contracts.CandidateFixtureResult {
		t.Fatalf("verified candidate result rejected: %+v %v", o, err)
	}
	for _, change := range []struct{ field, value string }{
		{"candidate_workspace_absent", ""},
		{"candidate_result_sha256", strings.Repeat("a", 64)},
		{"candidate_result_base64", ""},
		{"candidate_result_base64", "bad-padding"},
		{"candidate_result_base64", base64.StdEncoding.EncodeToString([]byte("substituted bytes"))},
		{"start_fenced", "false"},
		{"state", contracts.LaunchStopped},
	} {
		t.Run(change.field, func(t *testing.T) {
			previous := values[change.field]
			values[change.field] = change.value
			defer func() { values[change.field] = previous }()
			if _, err := observation(in, values, time.Now().UTC()); err == nil {
				t.Fatal("accepted mismatched or incomplete writable candidate evidence")
			}
		})
	}
}

func TestNativeObservationBindsProfileCompanionAndArtifact(t *testing.T) {
	request := launchFixture(t).Request
	request.Kind = contracts.KindCodexSmoke
	request.ProfileSHA256 = NativeProfileSHA256()
	in, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	values := exitResponse(in)
	values["exit_code"] = "0"
	values["profile_sha256"] = request.ProfileSHA256
	values["companion_unit"] = in.CompanionUnit()
	values["companion_invocation_id"] = strings.Repeat("d", 32)
	values["companion_absent"] = "true"
	values["native_artifact_sha256"] = contracts.SHA256([]byte("FACTORY_SMOKE_OK"))
	o, err := observation(in, values, time.Now().UTC())
	if err != nil || o.Native.Result == nil || o.Native.Result.UsageSource != "synthetic" || o.Native.Result.OutputTokens != 4 {
		t.Fatalf("expected exact synthetic result: %+v %v", o, err)
	}
	for _, tc := range []struct{ field, wrong string }{
		{"profile_sha256", strings.Repeat("f", 64)}, {"companion_unit", "other-gate.service"},
		{"companion_invocation_id", ""}, {"companion_absent", "false"},
		{"native_artifact_sha256", strings.Repeat("f", 64)}, {"exit_code", "124"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			original := values[tc.field]
			values[tc.field] = tc.wrong
			defer func() { values[tc.field] = original }()
			if _, err := observation(in, values, time.Now().UTC()); err == nil {
				t.Fatal("accepted inconsistent native result evidence")
			}
		})
	}
}

// The guest journal binds its invocation and the host persists the first
// observed invocation. Even a syntactically valid foreign invocation must not
// release the host reservation.
func TestForeignInvocationResponseCannotReleaseHostLease(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	in := launchFixture(t)
	svc := worker.Service{Root: root, Runner: responseRunner{}}
	started, err := svc.Start(t.Context(), in.Request)
	if err != nil || started.State != contracts.LaunchRunning || started.Observation.InvocationID != invocationID {
		t.Fatalf("fixture was not recorded as running: %+v %v", started, err)
	}
	stopped, err := svc.Stop(t.Context(), in.Request.Ref)
	if err != nil || stopped.State != contracts.LaunchCancelPending || !stopped.LeaseOccupied || stopped.Observation.InvocationID != invocationID {
		t.Fatalf("a foreign invocation altered the lease: %+v %v", stopped, err)
	}
}

type responseRunner struct{}

func (responseRunner) Start(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	values := exitResponse(in)
	values["state"] = "running"
	return observation(in, values, time.Now().UTC())
}

func (responseRunner) Observe(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return observation(in, exitResponse(in), time.Now().UTC())
}

func (responseRunner) Stop(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	values := exitResponse(in)
	values["state"] = "stopped"
	values["invocation_id"] = strings.Repeat("a", 32)
	return observation(in, values, time.Now().UTC())
}

func TestPropertiesRejectsAmbiguousControlFrames(t *testing.T) {
	got, err := properties("state=running\ninvocation_id=\n")
	if err != nil || got["state"] != "running" || len(got) != 2 {
		t.Fatalf("valid line protocol rejected: %v %v", got, err)
	}
	for _, body := range []string{
		"\n", "state", "=running\n", "state=running\nstate=stopped\n", "State=running\n",
		"\tstate=running\n", "state=running\r\n", "state=run\x00ning\n", "state=" + strings.Repeat("x", 257) + "\n",
	} {
		if _, err := properties(body); err == nil {
			t.Errorf("accepted malformed control frame %q", body)
		}
	}
}

func TestBoundedBufferDrainsOverflow(t *testing.T) {
	b := &boundedBuffer{limit: 5}
	if n, err := b.Write([]byte("abc")); n != 3 || err != nil || b.overflow {
		t.Fatalf("error during first bounded write: n=%d err=%v", n, err)
	}
	stream := io.MultiReader(strings.NewReader("de"), strings.NewReader("fgh"), strings.NewReader("ijk"))
	if n, err := io.Copy(b, stream); n != 8 || err != nil || !b.overflow || b.data.String() != "abcde" {
		t.Fatalf("did not drain the full stream while retaining its prefix: n=%d err=%v data=%q overflow=%v", n, err, b.data.String(), b.overflow)
	}
}
