//go:build integration

package integration

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	enumspb "go.temporal.io/api/enums/v1"
)

func TestLocalOperator(t *testing.T) {
	limaHome, limaPath := os.Getenv("FACTORY_TEST_LIMA_HOME"), os.Getenv("FACTORY_TEST_LIMA_PATH")
	if limaHome == "" && limaPath == "" {
		t.Skip("set FACTORY_TEST_LIMA_HOME and FACTORY_TEST_LIMA_PATH for the disposable guest acceptance check")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	t.Cleanup(cancel)
	root := t.TempDir()
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	factory, factoryd, worker := filepath.Join(root, "factory"), filepath.Join(root, "factoryd"), filepath.Join(root, "factory-worker")
	for _, bin := range []string{factory, factoryd, worker} {
		command(t, repo, "go", "build", "-buildvcs=false", "-o", bin, "./cmd/"+filepath.Base(bin))
	}
	port := freePort(t)
	address := net.JoinHostPort("127.0.0.1", port)
	start(t, ctx, repo, filepath.Join(repo, "scripts", "start-temporal.sh"), filepath.Join(root, "temporal"), port)
	c := dial(t, ctx, address)
	command(t, root, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	pair := decode[fixture.Pair](t, command(t, root, factory, "fixture", "--dir", filepath.Join(root, "targets"),
		"--object-format", "sha256", "--project-mode", "shared", "--port", port))
	journal, config := filepath.Join(root, "journal"), filepath.Join(root, "worker.json")
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, config, lima.WorkerConfig{SchemaVersion: contracts.Version, StateRoot: journal, LimaPath: limaPath, LimaHome: limaHome, Instance: "factory-f03"})
	socketDir, err := os.MkdirTemp("/tmp", "factory-op-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })

	daemon := func(target fixture.Target, socket string) *process {
		args := []string{"--enrollment", target.Enrollment, "--worker-config", config}
		if socket != "" {
			args = append(args, "--operator-socket", socket, "--operator-receipt", target.Receipt)
		}
		return start(t, ctx, root, factoryd, args...)
	}
	socketA, socketB := filepath.Join(socketDir, "a.sock"), filepath.Join(socketDir, "b.sock")
	a, b := pair.Repositories[0], pair.Repositories[1]
	enroll := func(target fixture.Target) {
		type doctorReply struct {
			Enrollment *contracts.Enrollment `json:"worker_enrollment"`
		}
		doctor := decode[doctorReply](t, command(t, root, worker, "doctor", "--config", config, "--enrollment", target.Enrollment))
		if doctor.Enrollment == nil {
			t.Fatal("worker doctor returned no bound enrollment")
		}
		write(t, target.Enrollment, doctor.Enrollment)
		manifest := read[contracts.Manifest](t, target.Manifest)
		manifest.ExecuteWorker, manifest.DelaySeconds = true, contracts.MaxDelay
		write(t, target.Manifest, manifest)
		boot := daemon(target, "")
		receipt := decode[contracts.EnrollmentReceipt](t, command(t, root, factory, "enroll", "--enrollment", target.Enrollment, "--receipt", target.Receipt))
		until(t, ctx, 15*time.Second, "bootstrap poller to process the enrollment", func() bool {
			events := history(t, ctx, c, contracts.RunRef{WorkflowID: receipt.WorkflowID, RunID: receipt.RunID})
			return count(events, enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED) > 0
		})
		boot.stop(t, syscall.SIGTERM)
	}
	enroll(a)
	enroll(b)
	foreign := filepath.Join(socketDir, "foreign.sock")
	if out, err := invoke(ctx, root, factoryd, "--enrollment", b.Enrollment, "--worker-config", config,
		"--operator-socket", foreign, "--operator-receipt", a.Receipt); err == nil || !strings.Contains(string(out), "receipt") {
		t.Fatal("daemon accepted a receipt belonging to a different enrollment")
	}
	if _, err := os.Lstat(foreign); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("daemon exposed an operator socket before receipt verification")
	}
	ma, mb := read[contracts.Manifest](t, a.Manifest), read[contracts.Manifest](t, b.Manifest)
	if ma.TaskID != mb.TaskID || ma.SubmissionID != mb.SubmissionID || ma.Scope == mb.Scope || ma.Scope.ProjectID != mb.Scope.ProjectID {
		t.Fatal("fixture does not exercise colliding local IDs within distinct repositories")
	}
	online := func(socket string) {
		t.Helper()
		until(t, ctx, 10*time.Second, "owner socket startup", func() bool {
			info, err := os.Lstat(socket)
			return err == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm() == 0o600
		})
	}
	pollerA, pollerB := daemon(a, socketA), daemon(b, socketB)
	online(socketA)
	online(socketB)
	submit := func(target fixture.Target) contracts.Admission {
		return decode[contracts.Admission](t, command(t, root, factory, "submit",
			"--enrollment", target.Enrollment, "--receipt", target.Receipt, "--manifest", target.Manifest))
	}
	admittedA, admittedB := submit(a), submit(b)
	if admittedA.Run.RunID == "" || admittedB.Run.RunID == "" || admittedA.Run == admittedB.Run {
		t.Fatal("fixture did not start two exact children")
	}
	args := func(operation, socket string, target fixture.Target, id string) []string {
		return []string{"operator", operation, "--socket", socket, "--manifest", target.Manifest, "--run-id", id}
	}
	call := func(operation, socket string, target fixture.Target, id string) contracts.Admission {
		return decode[contracts.Admission](t, command(t, root, factory, args(operation, socket, target, id)...))
	}
	running := func(socket string, target fixture.Target, id string) contracts.LaunchReceipt {
		t.Helper()
		var current contracts.Admission
		until(t, ctx, 18*time.Second, "actual worker to start", func() bool {
			current = call("status", socket, target, id)
			return current.Process != nil && current.Process.Receipt != nil &&
				current.Process.Receipt.State == contracts.LaunchRunning && current.Process.Receipt.Observation != nil
		})
		ref := filepath.Join(root, id+"-ref.json")
		write(t, ref, current.Process.Call.Request.Ref)
		t.Cleanup(func() {
			stop, end := context.WithTimeout(context.Background(), 10*time.Second)
			defer end()
			if _, err := invoke(stop, root, worker, "cancel", "--config", config, "--ref", ref); err != nil {
				t.Errorf("worker cleanup failed: %v", err)
			}
		})
		return *current.Process.Receipt
	}
	originalA, originalB := running(socketA, a, admittedA.Run.RunID), running(socketB, b, admittedB.Run.RunID)
	reject(t, root, contracts.CodeConflict, factory, args("status", socketA, b, admittedB.Run.RunID)...)
	reject(t, root, contracts.CodeConflict, factory, args("cancel", socketA, a, admittedB.Run.RunID)...)
	reject(t, root, contracts.CodeConflict, factory, args("reconcile", socketB, b, admittedA.Run.RunID)...)
	pollerA.stop(t, syscall.SIGTERM)
	if _, err := os.Lstat(socketA); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("graceful daemon stop did not remove its socket")
	}
	surviving := decode[contracts.LaunchReceipt](t, command(t, root, worker, "status", "--config", config,
		"--ref", filepath.Join(root, admittedA.Run.RunID+"-ref.json")))
	if surviving.State != contracts.LaunchRunning || surviving.Observation == nil ||
		surviving.Observation.InvocationID != originalA.Observation.InvocationID {
		t.Fatal("daemon shutdown replaced or stopped the supervised invocation")
	}
	pollerA = daemon(a, socketA)
	online(socketA)
	call("status", socketA, a, admittedA.Run.RunID)
	pollerA.stop(t, syscall.SIGKILL)
	if info, err := os.Lstat(socketA); err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatal("expected crash to leave a stale socket inode")
	}
	pollerA = daemon(a, socketA)
	recovered := contracts.Admission{}
	until(t, ctx, 10*time.Second, "stale socket recovery after daemon crash", func() bool {
		out, err := invoke(ctx, root, factory, args("reconcile", socketA, a, admittedA.Run.RunID)...)
		if err != nil {
			return false
		}
		recovered = decode[contracts.Admission](t, out)
		return true
	})
	if recovered.Process == nil || recovered.Process.Receipt == nil || recovered.Process.Receipt.Observation == nil ||
		recovered.Process.Receipt.Observation.InvocationID != originalA.Observation.InvocationID {
		t.Fatal("reconcile did not recover the original invocation")
	}
	stop := func(socket string, target fixture.Target, id string, initial contracts.LaunchReceipt) {
		t.Helper()
		call("cancel", socket, target, id)
		var stopped contracts.Admission
		until(t, ctx, 18*time.Second, "exact cancellation and stop proof", func() bool {
			stopped = call("status", socket, target, id)
			return stopped.Process != nil && stopped.Process.State == "STOPPED"
		})
		p := stopped.Process
		if stopped.Artifact != nil || !p.CancellationRequested || p.Receipt == nil || p.Receipt.LeaseOccupied || p.Receipt.Observation == nil ||
			!p.Receipt.Observation.StopProof.Complete() || p.Receipt.Observation.InvocationID != initial.Observation.InvocationID {
			t.Fatal("stopped task did not preserve exact invocation and confirmed cleanup")
		}
	}
	stop(socketA, a, admittedA.Run.RunID, originalA)
	peer := decode[contracts.LaunchReceipt](t, command(t, root, worker, "status", "--config", config,
		"--ref", filepath.Join(root, admittedB.Run.RunID+"-ref.json")))
	if peer.State != contracts.LaunchRunning || peer.Observation == nil ||
		peer.Observation.InvocationID != originalB.Observation.InvocationID {
		t.Fatal("canceling one repository interrupted the peer invocation")
	}
	stop(socketB, b, admittedB.Run.RunID, originalB)
	pollerA.stop(t, syscall.SIGTERM)
	pollerB.stop(t, syscall.SIGTERM)
	t.Log("two different admitted children with colliding local IDs; foreign manifest and child denied; graceful shutdown and crash preserved invocation; exact reconciliation and two confirmed stops; peer continued")
}
