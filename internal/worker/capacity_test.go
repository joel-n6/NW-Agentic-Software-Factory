package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func capacityRequest(project, step string) contracts.LaunchRequest {
	r := fixture()
	r.Ref.Scope.ProjectID, r.Ref.StepID = project, step
	return r
}

func enrollCapacity(t *testing.T, root string, host, projectA, projectB int) {
	t.Helper()
	err := EnrollCapacity(t.Context(), root, CapacityLimits{SchemaVersion: contracts.Version, Host: host,
		Projects: []ProjectCapacity{{ProjectID: "project-a", Limit: projectA}, {ProjectID: "project-b", Limit: projectB}}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCapacityRejectsNewWorkAndPreservesExistingIdentity(t *testing.T) {
	root := privateRoot(t)
	enrollCapacity(t, root, 2, 1, 2)
	enrollCapacity(t, root, 2, 1, 2)
	err := EnrollCapacity(t.Context(), root, CapacityLimits{SchemaVersion: contracts.Version, Host: 3,
		Projects: []ProjectCapacity{{ProjectID: "project-a", Limit: 1}, {ProjectID: "project-b", Limit: 2}}})
	assertWorkerCode(t, err, contracts.CodeConflict)

	a, aNext := capacityRequest("project-a", "first"), capacityRequest("project-a", "second")
	b, bNext := capacityRequest("project-b", "first"), capacityRequest("project-b", "second")
	svc := Service{Root: root, Runner: testRunner{start: running, observe: running}}
	mustStart(t, svc, a)
	_, err = svc.Start(t.Context(), aNext)
	assertWorkerCode(t, err, contracts.CodeCapacity)
	if _, err = os.Stat(stepFile(t, root, aNext.Ref, intentFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied request reserved a step: %v", err)
	}
	mustStart(t, svc, b)
	_, err = svc.Start(t.Context(), bNext)
	assertWorkerCode(t, err, contracts.CodeCapacity)
	unenrolled := capacityRequest("project-c", "first")
	_, err = svc.Start(t.Context(), unenrolled)
	assertWorkerCode(t, err, contracts.CodeInvalid)
	if replay := mustStart(t, svc, a); replay.State != contracts.LaunchRunning {
		t.Fatalf("capacity blocked an existing launch observation: %+v", replay)
	}
	changed := a
	changed.OutputLimit++
	_, err = svc.Start(t.Context(), changed)
	assertWorkerCode(t, err, contracts.CodeConflict)
}

func TestCapacityHoldsMissingLineageAndFailsClosedOnIncompleteEnrollment(t *testing.T) {
	root := privateRoot(t)
	enrollCapacity(t, root, 3, 1, 1)
	a := capacityRequest("project-a", "first")
	svc := Service{Root: root, Runner: testRunner{start: running, observe: running}}
	mustStart(t, svc, a)
	if err := os.Remove(stepFile(t, root, a.Ref, receiptFile)); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Start(t.Context(), capacityRequest("project-a", "second"))
	assertWorkerCode(t, err, contracts.CodeUnknown)
	b := capacityRequest("project-b", "first")
	mustStart(t, svc, b)
	if err := os.Remove(filepath.Join(root, capacityDir, capacityFile)); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Start(t.Context(), capacityRequest("project-b", "new"))
	assertWorkerCode(t, err, contracts.CodeUnknown)
	if replay := mustStart(t, svc, b); replay.State != contracts.LaunchRunning {
		t.Fatalf("incomplete policy prevented recovery of an enrolled launch: %+v", replay)
	}
}

func TestManagedCapacityPinBlocksMissingAndChangedEnrollmentButAllowsRecovery(t *testing.T) {
	root := privateRoot(t)
	limits := CapacityLimits{SchemaVersion: contracts.Version, Host: 2, Projects: []ProjectCapacity{
		{ProjectID: "project-a", Limit: 1}, {ProjectID: "project-b", Limit: 1},
	}}
	pin, err := limits.Digest()
	if err != nil {
		t.Fatal(err)
	}
	limits.Projects[0], limits.Projects[1] = limits.Projects[1], limits.Projects[0]
	if reordered, err := limits.Digest(); err != nil || reordered != pin {
		t.Fatalf("reordering the input changed its capacity identity: %s %v", reordered, err)
	}
	if err := EnrollCapacity(t.Context(), root, limits); err != nil {
		t.Fatal(err)
	}
	stop := func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		o := observed(in, contracts.LaunchStopped)
		o.StopProof = stopProof()
		return o, nil
	}
	svc := Service{Root: root, CapacitySHA256: pin, Runner: testRunner{start: running, observe: running, stop: stop}}
	first := capacityRequest("project-a", "first")
	mustStart(t, svc, first)
	if err := os.Rename(filepath.Join(root, capacityDir), filepath.Join(privateRoot(t), "backup")); err != nil {
		t.Fatal(err)
	}
	demand := capacityRequest("project-b", "fresh")
	_, err = svc.Start(t.Context(), demand)
	assertWorkerCode(t, err, contracts.CodeUnknown)
	if _, err := os.Stat(stepFile(t, root, demand.Ref, intentFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing enrollment caused a launch intent: %v", err)
	}
	if got := mustStart(t, svc, first); got.State != contracts.LaunchRunning {
		t.Fatalf("missing policy blocked exact retry: %+v", got)
	}
	if got := mustObserve(t, svc, first.Ref); got.State != contracts.LaunchRunning {
		t.Fatalf("missing policy blocked observation: %+v", got)
	}
	stopped, err := svc.Stop(t.Context(), first.Ref)
	if err != nil || stopped.LeaseOccupied || stopped.State != contracts.LaunchStopped {
		t.Fatalf("missing policy blocked cleanup: %+v %v", stopped, err)
	}

	limits.Host++
	if err := EnrollCapacity(t.Context(), root, limits); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Start(t.Context(), demand)
	assertWorkerCode(t, err, contracts.CodeConflict)
	late := svc
	late.now = func() time.Time { return first.Deadline.Add(time.Second) }
	if got := mustStart(t, late, first); got.State != contracts.LaunchStopped || got.LeaseOccupied {
		t.Fatalf("changed policy blocked late exact replay: %+v", got)
	}
	late.CapacitySHA256 = "malformed"
	late.now = nil
	_, err = late.Start(t.Context(), demand)
	assertWorkerCode(t, err, contracts.CodeInvalid)
}

func TestPreparedRetryDoesNotConsultRetiredInputsOrMissingCapacity(t *testing.T) {
	root := privateRoot(t)
	limits := CapacityLimits{SchemaVersion: contracts.Version, Host: 1,
		Projects: []ProjectCapacity{{ProjectID: "project-a", Limit: 1}}}
	pin, err := limits.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if err := EnrollCapacity(t.Context(), root, limits); err != nil {
		t.Fatal(err)
	}
	request := capacityRequest("project-a", "prepared-step")
	prepared := false
	svc := Service{Root: root, CapacitySHA256: pin, Runner: testRunner{start: func(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if !prepared {
			t.Fatal("runner started before preparation")
		}
		return running(ctx, in)
	}, observe: running}, Prepare: func(context.Context, contracts.LaunchRequest) error {
		prepared = true
		return nil
	}}
	first := mustStart(t, svc, request)
	if err := os.Rename(filepath.Join(root, capacityDir), filepath.Join(privateRoot(t), "retired")); err != nil {
		t.Fatal(err)
	}
	svc.Prepare = func(context.Context, contracts.LaunchRequest) error {
		t.Fatal("existing launch consulted retired inputs")
		return nil
	}
	if replay := mustStart(t, svc, request); replay.RequestDigest != first.RequestDigest ||
		replay.Observation.InvocationID != first.Observation.InvocationID || !replay.LeaseOccupied {
		t.Fatalf("prepared retry did not reconcile the original lease: %+v", replay)
	}
	request.OutputLimit++
	_, err = svc.Start(t.Context(), request)
	assertWorkerCode(t, err, contracts.CodeConflict)
}

type capacityProcessRequest struct {
	Root   string
	Launch contracts.LaunchRequest
	Mode   string
	Marker string
}

type capacityProcessResult struct {
	Receipt contracts.LaunchReceipt
	Code    string
}

func TestCapacityProcessFixture(t *testing.T) {
	if os.Getenv("FACTORY_TEST_CAPACITY_PROCESS") != "1" {
		return
	}
	var req capacityProcessRequest
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		t.Fatal(err)
	}
	start := func(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if err := os.WriteFile(req.Marker, []byte("started\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if req.Mode == "crash" {
			os.Exit(17)
		}
		if req.Mode == "wait" {
			for {
				if _, err := os.Stat(req.Marker + ".continue"); err == nil {
					break
				}
				select {
				case <-ctx.Done():
					return contracts.RunnerObservation{}, ctx.Err()
				case <-time.After(15 * time.Millisecond):
				}
			}
		}
		return running(ctx, in)
	}
	observe := running
	var now func() time.Time
	if req.Mode == "late-retry" {
		now = func() time.Time { return req.Launch.Deadline.Add(time.Second) }
		observe = func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			out := observed(in, contracts.LaunchExited)
			out.StopProof = stopProof()
			code := 0
			out.ExitCode = &code
			return out, nil
		}
	}
	svc := Service{Root: req.Root, Runner: testRunner{start: start, observe: observe}, now: now}
	result, err := svc.Start(t.Context(), req.Launch)
	var coded *contracts.Error
	if err != nil && !errors.As(err, &coded) {
		t.Fatal(err)
	}
	out := capacityProcessResult{Receipt: result}
	if coded != nil {
		out.Code = coded.Code
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func launchCapacityProcess(ctx context.Context, executable string, req capacityProcessRequest) *exec.Cmd {
	payload, err := json.Marshal(req)
	if err != nil {
		panic(err)
	}
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestCapacityProcessFixture$")
	cmd.Env = append(os.Environ(), "FACTORY_TEST_CAPACITY_PROCESS=1", "GORACE=atexit_sleep_ms=0")
	cmd.Stdin = bytes.NewReader(payload)
	return cmd
}

func runCapacityProcess(ctx context.Context, executable string, req capacityProcessRequest) (capacityProcessResult, error) {
	raw, err := launchCapacityProcess(ctx, executable, req).Output()
	if err != nil {
		return capacityProcessResult{}, err
	}
	var got capacityProcessResult
	err = json.Unmarshal(raw, &got)
	return got, err
}

func TestIndependentWorkerProcessesRaceForOneSlotPerProject(t *testing.T) {
	root, evidence := privateRoot(t), privateRoot(t)
	enrollCapacity(t, root, 2, 1, 1)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	type entry struct {
		project, marker string
		result          capacityProcessResult
		err             error
	}
	results := make([]entry, 8)
	var wait sync.WaitGroup
	for n := range results {
		wait.Go(func() {
			project := []string{"project-a", "project-b"}[n%2]
			step := fmt.Sprintf("step-%d", n)
			marker := filepath.Join(evidence, step)
			r, err := runCapacityProcess(ctx, bin, capacityProcessRequest{Root: root, Launch: capacityRequest(project, step), Marker: marker})
			results[n] = entry{project, marker, r, err}
		})
	}
	wait.Wait()
	starts := map[string]int{}
	for _, got := range results {
		if got.err != nil {
			t.Fatal(got.err)
		}
		_, err := os.Stat(got.marker)
		if got.result.Code == "" {
			if err != nil || got.result.Receipt.State != contracts.LaunchRunning {
				t.Fatalf("admitted process lacks running evidence: %+v %v", got, err)
			}
			starts[got.project]++
		} else if !errors.Is(err, os.ErrNotExist) || (got.result.Code != contracts.CodeCapacity && got.result.Code != contracts.CodeUnknown) {
			t.Fatalf("denied launch entered the runner or used an unexpected code: %+v %v", got, err)
		}
	}
	if starts["project-a"] != 1 || starts["project-b"] != 1 {
		t.Fatalf("process race admitted an invalid number of launches: %v", starts)
	}
}

func TestCapacitySurvivesProcessDeathAndLateRetry(t *testing.T) {
	root, evidence := privateRoot(t), privateRoot(t)
	enrollCapacity(t, root, 2, 1, 1)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a := capacityRequest("project-a", "first")
	crash := capacityProcessRequest{Root: root, Launch: a, Mode: "crash", Marker: filepath.Join(evidence, "crash")}
	cmd := launchCapacityProcess(ctx, bin, crash)
	err = cmd.Run()
	var crashed *exec.ExitError
	if !errors.As(err, &crashed) || crashed.ExitCode() != 17 {
		t.Fatalf("worker process did not die inside Start: %v", err)
	}
	if _, err := os.Stat(crash.Marker); err != nil {
		t.Fatal(err)
	}
	next := capacityProcessRequest{Root: root, Launch: capacityRequest("project-a", "next"), Marker: filepath.Join(evidence, "next")}
	if denied, err := runCapacityProcess(ctx, bin, next); err != nil || denied.Code != contracts.CodeUnknown {
		t.Fatalf("restart released unconfirmed project capacity: %+v %v", denied, err)
	}
	peer := capacityProcessRequest{Root: root, Launch: capacityRequest("project-b", "first"), Marker: filepath.Join(evidence, "peer")}
	if admitted, err := runCapacityProcess(ctx, bin, peer); err != nil || admitted.Receipt.State != contracts.LaunchRunning {
		t.Fatalf("unconfirmed launch blocked an enrolled peer with an available slot: %+v %v", admitted, err)
	}
	retry := crash
	retry.Mode, retry.Marker = "late-retry", filepath.Join(evidence, "retry")
	terminal, err := runCapacityProcess(ctx, bin, retry)
	if err != nil || terminal.Code != "" || terminal.Receipt.LeaseOccupied || terminal.Receipt.State != contracts.LaunchExited ||
		!terminal.Receipt.DeadlineElapsed {
		t.Fatalf("late matching retry did not record the exact stop: %+v %v", terminal, err)
	}
	if _, err := os.Stat(retry.Marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("late retry entered Start again: %v", err)
	}
	if reused, err := runCapacityProcess(ctx, bin, next); err != nil || reused.Code != "" || reused.Receipt.State != contracts.LaunchRunning {
		t.Fatalf("durable exact stop did not permit the next launch: %+v %v", reused, err)
	}
}

func TestPeerProcessCanStartDuringDuplicateStepWait(t *testing.T) {
	root, evidence := privateRoot(t), privateRoot(t)
	enrollCapacity(t, root, 2, 1, 1)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	launch := capacityProcessRequest{Root: root, Launch: capacityRequest("project-a", "first"), Mode: "wait", Marker: filepath.Join(evidence, "waiting")}
	start := make(chan error, 1)
	go func() { _, err := runCapacityProcess(ctx, bin, launch); start <- err }()
	for {
		if _, err := os.Stat(launch.Marker); err == nil {
			break
		}
		select {
		case err := <-start:
			t.Fatalf("worker ended before entering the blocked backend: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(15 * time.Millisecond):
		}
	}
	duplicate := launch
	duplicate.Mode, duplicate.Marker = "", filepath.Join(evidence, "duplicate")
	duplicateProcess := launchCapacityProcess(ctx, bin, duplicate)
	if err := duplicateProcess.Start(); err != nil {
		t.Fatal(err)
	}
	peer := capacityProcessRequest{Root: root, Launch: capacityRequest("project-b", "first"), Marker: filepath.Join(evidence, "peer")}
	peerCtx, stopPeer := context.WithTimeout(ctx, 4*time.Second)
	admitted, peerErr := runCapacityProcess(peerCtx, bin, peer)
	stopPeer()
	if err := os.WriteFile(launch.Marker+".continue", []byte("continue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-start; err != nil {
		t.Fatal(err)
	}
	if err := duplicateProcess.Wait(); err != nil {
		t.Fatal(err)
	}
	if peerErr != nil || admitted.Code != "" || admitted.Receipt.State != contracts.LaunchRunning {
		t.Fatalf("same-step lock wait blocked peer admission: %+v %v", admitted, peerErr)
	}
	if _, err = os.Stat(duplicate.Marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("duplicate dispatched another runner: %v", err)
	}
}

func TestManagedCapacitySelectionRequiresEnrolledPin(t *testing.T) {
	root := privateRoot(t)
	if err := ValidateCapacitySelection(root, ""); err != nil {
		t.Fatal(err)
	}
	limits := CapacityLimits{SchemaVersion: contracts.Version, Host: 1,
		Projects: []ProjectCapacity{{ProjectID: "project", Limit: 1}}}
	if err := EnrollCapacity(t.Context(), root, limits); err != nil {
		t.Fatal(err)
	}
	digest, err := limits.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateCapacitySelection(root, ""); err == nil {
		t.Fatal("a managed route silently dropped its enrolled capacity pin")
	}
	if err := ValidateCapacitySelection(root, contracts.SHA256([]byte("other pool"))); err == nil {
		t.Fatal("a managed route accepted an unrelated capacity pin")
	}
	if err := ValidateCapacitySelection(root, digest); err != nil {
		t.Fatal(err)
	}
}
