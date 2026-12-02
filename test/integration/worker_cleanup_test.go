//go:build integration

package integration

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// lostObservation cuts the test connection to only one exact fixture. It
// cannot dispatch a command or change the guest, the peer, or either journal.
type lostObservation struct {
	worker.Runner
	ref contracts.LaunchRef
}

func (r lostObservation) Observe(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	if in.Request.Ref == r.ref {
		return contracts.RunnerObservation{}, errors.New("synthetic observation outage")
	}
	return r.Runner.Observe(ctx, in)
}

func (r lostObservation) Stop(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	if in.Request.Ref == r.ref {
		return contracts.RunnerObservation{}, errors.New("synthetic stop transport outage")
	}
	return r.Runner.Stop(ctx, in)
}

func TestLimaFixtureChildCleanup(t *testing.T) {
	limaHome, limaBinary := os.Getenv("FACTORY_TEST_LIMA_HOME"), os.Getenv("FACTORY_TEST_LIMA_PATH")
	if limaHome == "" && limaBinary == "" {
		t.Skip("set FACTORY_TEST_LIMA_HOME and FACTORY_TEST_LIMA_PATH for the disposable guest acceptance check")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	dir := t.TempDir()
	root := filepath.Join(dir, "journal")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := lima.WorkerConfig{SchemaVersion: contracts.Version, StateRoot: root, LimaPath: limaBinary, LimaHome: limaHome, Instance: "factory-f03"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	runner := cfg.Runner()
	identity, err := runner.Identity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	limits := worker.CapacityLimits{SchemaVersion: contracts.Version, Host: 2,
		Projects: []worker.ProjectCapacity{{ProjectID: "cleanup-fixture", Limit: 2}}}
	cfg.CapacitySHA256, err = limits.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.EnrollCapacity(ctx, root, limits); err != nil {
		t.Fatal(err)
	}

	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	binary := filepath.Join(dir, "factory-worker")
	command(t, repo, "go", "build", "-buildvcs=false", "-o", binary, "./cmd/factory-worker")
	configPath := filepath.Join(dir, "worker.json")
	write(t, configPath, cfg)

	// The guest retains old launch fences between repeated test invocations.
	runID := rand.Text()
	newRequest := func(label string) contracts.LaunchRequest {
		now := time.Now().UTC().Truncate(time.Second)
		return contracts.LaunchRequest{
			SchemaVersion: contracts.Version, Kind: contracts.KindFixture,
			Ref: contracts.LaunchRef{
				Scope:  contracts.Scope{ProjectID: "cleanup-fixture", RepositoryID: label, SourceID: "synthetic"},
				Run:    contracts.RunRef{WorkflowID: "cleanup-" + label, RunID: runID},
				StepID: "fixed-sleep", AttemptID: "attempt-1", LaunchID: "launch-1",
			},
			RunnerID: identity.RunnerID, BootID: identity.BootID, IssuedAt: now, Deadline: now.Add(90 * time.Second),
			FixtureSeconds: 60, OutputLimit: 4096,
		}
	}
	start := func(request contracts.LaunchRequest) contracts.LaunchReceipt {
		t.Helper()
		t.Cleanup(func() {
			stopCtx, stop := context.WithTimeout(context.Background(), 25*time.Second)
			defer stop()
			if receipt, err := (worker.Service{Root: root, Runner: runner, CapacitySHA256: cfg.CapacitySHA256}).Stop(stopCtx, request.Ref); err != nil ||
				receipt.LeaseOccupied || receipt.Observation == nil || !receipt.Observation.StopProof.Complete() {
				t.Errorf("fixture cleanup left an unresolved launch %s: %v", request.Ref.Scope.RepositoryID, err)
			}
		})
		persisted := filepath.Join(dir, request.Ref.Scope.RepositoryID+"-request.json")
		write(t, persisted, request)
		got := decode[contracts.LaunchReceipt](t, command(t, dir, binary, "start", "--config", configPath, "--request", persisted))
		if got.State != contracts.LaunchRunning || got.Observation == nil || !got.LeaseOccupied {
			t.Fatalf("fixture did not reach running: %+v", got)
		}
		return got
	}

	firstReq, peerReq := newRequest("repo-a"), newRequest("repo-b")
	first, peer := start(firstReq), start(peerReq)
	firstHelper, peerHelper := observeSleep(t, ctx, cfg, first.UnitName), observeSleep(t, ctx, cfg, peer.UnitName)
	if first.UnitName == peer.UnitName || firstHelper.PID == peerHelper.PID {
		t.Fatal("fixture and peer did not have distinct units and helpers")
	}

	faulted := worker.Service{Root: root, Runner: lostObservation{Runner: runner, ref: firstReq.Ref}, CapacitySHA256: cfg.CapacitySHA256}
	unknown, err := faulted.Observe(ctx, firstReq.Ref)
	if err != nil || unknown.State != contracts.LaunchUnknown || !unknown.LeaseOccupied || unknown.RequestDigest != first.RequestDigest {
		t.Fatalf("observation outage did not retain the exact occupied reservation: %+v %v", unknown, err)
	}
	pending, err := faulted.Stop(ctx, firstReq.Ref)
	if err != nil || pending.State != contracts.LaunchCancelPending || pending.CancelRequestedAt == nil || !pending.LeaseOccupied {
		t.Fatalf("unconfirmed cancellation did not retain capacity: %+v %v", pending, err)
	}

	thirdReq := newRequest("repo-c")
	thirdRequest, thirdRef := filepath.Join(dir, "third-request.json"), filepath.Join(dir, "third-ref.json")
	write(t, thirdRequest, thirdReq)
	write(t, thirdRef, thirdReq.Ref)
	// A new CLI process has no access to the Go error shim. It still must
	// read the persisted uncertainty from the original host journal.
	reject(t, dir, contracts.CodeUnknown, binary, "start", "--config", configPath, "--request", thirdRequest)
	reject(t, dir, contracts.CodeMissingLineage, binary, "status", "--config", configPath, "--ref", thirdRef)
	reattached := decode[contracts.LaunchReceipt](t, command(t, dir, binary, "start", "--config", configPath,
		"--request", filepath.Join(dir, "repo-a-request.json")))
	if reattached.State != contracts.LaunchCancelPending || !reattached.LeaseOccupied ||
		reattached.RequestDigest != first.RequestDigest || reattached.Observation == nil ||
		reattached.Observation.InvocationID != first.Observation.InvocationID {
		t.Fatalf("duplicate start failed to reattach the original cancellation: %+v", reattached)
	}
	if current := observeSleep(t, ctx, cfg, first.UnitName); current != firstHelper {
		t.Fatal("unconfirmed cancellation lost the original helper")
	}

	firstRef := filepath.Join(dir, "first-ref.json")
	write(t, firstRef, firstReq.Ref)
	ended := decode[contracts.LaunchReceipt](t, command(t, dir, binary, "cancel", "--config", configPath, "--ref", firstRef))
	if ended.State != contracts.LaunchStopped || ended.LeaseOccupied || ended.RequestDigest != first.RequestDigest ||
		ended.CancelRequestedAt == nil || !ended.CancelRequestedAt.Equal(*pending.CancelRequestedAt) ||
		ended.Observation == nil || ended.Observation.InvocationID != first.Observation.InvocationID ||
		!ended.Observation.StopProof.Complete() {
		t.Fatalf("late stop did not reconcile the original invocation: %+v", ended)
	}
	later := decode[contracts.LaunchReceipt](t, command(t, dir, binary, "status", "--config", configPath, "--ref", firstRef))
	if later.State != contracts.LaunchStopped || later.RequestDigest != ended.RequestDigest ||
		later.Observation == nil || later.Observation.InvocationID != ended.Observation.InvocationID {
		t.Fatalf("restart did not retain terminal proof: %+v", later)
	}
	if _, err := sampleFixtureUnit(ctx, cfg, first.UnitName, firstHelper); err != nil {
		t.Fatalf("original helper or unit survived accepted stop proof: %v", err)
	}

	peerRef := filepath.Join(dir, "peer-ref.json")
	write(t, peerRef, peerReq.Ref)
	peerAfter := decode[contracts.LaunchReceipt](t, command(t, dir, binary, "status", "--config", configPath, "--ref", peerRef))
	if peerAfter.State != contracts.LaunchRunning || peerAfter.Observation == nil ||
		peerAfter.Observation.InvocationID != peer.Observation.InvocationID || observeSleep(t, ctx, cfg, peer.UnitName) != peerHelper {
		t.Fatal("canceling the selected fixture changed its peer invocation or helper")
	}

	third := start(thirdReq)
	if third.UnitName == first.UnitName || third.UnitName == peer.UnitName {
		t.Fatal("capacity credit reused an existing unit")
	}
	t.Logf("selected %s and sleep PID/session %d/%d removed; peer %s and sleep PID/session %d/%d retained",
		first.UnitName, firstHelper.PID, firstHelper.Session, peer.UnitName, peerHelper.PID, peerHelper.Session)
}

type fixtureHelper struct {
	PID     int
	PPID    int
	Group   int
	Session int
	Start   uint64
}

func observeSleep(t *testing.T, ctx context.Context, cfg lima.WorkerConfig, unit string) fixtureHelper {
	t.Helper()
	var helper fixtureHelper
	until(t, ctx, 5*time.Second, "fixed sleep helper in a separate session in its worker cgroup", func() bool {
		var err error
		helper, err = sampleFixtureUnit(ctx, cfg, unit, fixtureHelper{})
		if err != nil {
			t.Fatal(err)
		}
		return helper.PID > 1
	})
	return helper
}

func sampleFixtureUnit(ctx context.Context, cfg lima.WorkerConfig, unit string, absent fixtureHelper) (fixtureHelper, error) {
	// The readback touches only the selected unit, members of that unit, and
	// the previously measured helper PID. It never signals processes.
	const readback = `
set -euo pipefail
unit=$1 pid=$2 start=$3
[[ $unit =~ ^factory-[a-f0-9]{64}\.service$ && $pid =~ ^[0-9]+$ && $start =~ ^[0-9]+$ ]]
expected=/system.slice/$unit
group=/sys/fs/cgroup$expected
if (( pid > 0 )); then
  [[ $(systemctl show --property=LoadState --value -- "$unit") = not-found && ! -e $group ]]
  # A terminated child can briefly remain as a zombie before PID 1 reaps it.
  for _ in {1..20}; do
    [[ -r /proc/$pid/stat ]] || exit 0
    observed=$(awk '{print $22}' "/proc/$pid/stat" 2>/dev/null) || exit 0
    [[ $observed = "$start" ]] || exit 0
    sleep 0.05
  done
  exit 1
fi
[[ $(systemctl show --property=ControlGroup --value -- "$unit") = "$expected" ]]
main=$(systemctl show --property=MainPID --value -- "$unit")
[[ $main =~ ^[1-9][0-9]*$ ]]
grep -Fxq "$main" "$group/cgroup.procs"
read -r main_group main_session < <(awk '{print $5, $6}' "/proc/$main/stat")
while IFS= read -r candidate; do
  [[ $candidate =~ ^[0-9]+$ ]] || exit 1
  [[ -r /proc/$candidate/comm ]] || continue
  [[ $(cat "/proc/$candidate/comm" 2>/dev/null) = sleep ]] || continue
  grep -Fxq "0::$expected" "/proc/$candidate/cgroup"
  read -r parent pgroup session started < <(awk '{print $4, $5, $6, $22}' "/proc/$candidate/stat")
  grep -Fxq "$parent" "$group/cgroup.procs"
  [[ $candidate = "$pgroup" && $candidate = "$session" && $session != "$main_session" && $pgroup != "$main_group" ]]
  printf '%s %s %s %s %s\n' "$candidate" "$parent" "$pgroup" "$session" "$started"
done < "$group/cgroup.procs"
`
	home, err := os.UserHomeDir()
	if err != nil {
		return fixtureHelper{}, err
	}
	query, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(query, cfg.LimaPath, "--tty=false", "shell", "--workdir", "/", cfg.Instance,
		"sudo", "-n", "/bin/bash", "-s", "--", unit, strconv.Itoa(absent.PID), strconv.FormatUint(absent.Start, 10))
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "LIMA_HOME=" + cfg.LimaHome}
	cmd.Stdin = strings.NewReader(readback)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fixtureHelper{}, fmt.Errorf("read worker unit membership: %w: %s", err, out)
	}
	var member fixtureHelper
	if len(out) == 0 {
		return member, nil
	}
	if _, err := fmt.Sscan(string(out), &member.PID, &member.PPID, &member.Group, &member.Session, &member.Start); err != nil {
		return fixtureHelper{}, fmt.Errorf("decode fixed helper identity: %w", err)
	}
	return member, nil
}
