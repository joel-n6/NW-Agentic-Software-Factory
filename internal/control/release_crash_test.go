package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	crashReleaseRoot  = "FACTORY_TEST_RELEASE_CRASH_ROOT"
	crashReleasePrior = "FACTORY_TEST_RELEASE_CRASH_PRIOR"
	crashReleasePoint = "FACTORY_TEST_RELEASE_CRASH_POINT"
)

func TestReleaseSelectionSurvivesWriterDeath(t *testing.T) {
	if path := os.Getenv(crashReleaseRoot); path != "" {
		runReleaseCrashWriter(t, path)
		return
	}

	root := releaseTestRoot(t)
	id := contracts.SHA256([]byte("crash fixture installation"))
	first, err := initializeRelease(root, id, releaseTestPair(t, "initial"))
	if err != nil {
		t.Fatal(err)
	}

	orphan := killReleaseWriter(t, root, first, "before")
	assertSelectedRelease(t, root, first.GenerationSHA256)
	assertCrashReleaseBytes(t, root, first)
	assertCrashReleaseBytes(t, root, orphan)
	requireReleaseError(t, contracts.CodeConflict, func() error {
		_, err := retainedRelease(t.Context(), root, first, orphan.GenerationSHA256)
		return err
	})

	selected := killReleaseWriter(t, root, first, "after")
	assertSelectedRelease(t, root, selected.GenerationSHA256)
	assertCrashReleaseBytes(t, root, selected)
	previous, err := retainedRelease(t.Context(), root, selected, first.GenerationSHA256)
	if err != nil || previous != first {
		t.Fatalf("previous selected release was not retained: %+v, %v", previous, err)
	}
	requireReleaseError(t, contracts.CodeConflict, func() error {
		_, err := retainedRelease(t.Context(), root, selected, orphan.GenerationSHA256)
		return err
	})
}

func assertCrashReleaseBytes(t *testing.T, root *os.Root, generation ReleaseGeneration) {
	t.Helper()
	record, err := readReleaseRecord(root, generation.InstallationID, generation.GenerationSHA256)
	if err != nil || record.view(generation.GenerationSHA256) != generation {
		t.Fatalf("release record did not survive intact: %+v, %v", record, err)
	}
	for role, sha := range map[string]string{"factory": generation.FactorySHA256, "factoryd": generation.FactoryDSHA256} {
		file, err := openPinnedBinary(releaseBinaryPath(root.Name(), generation.GenerationSHA256, role), sha)
		if err != nil {
			t.Fatalf("release %s bytes did not survive at the pinned digest: %v", role, err)
		}
		file.file.Close()
	}
}

func runReleaseCrashWriter(t *testing.T, path string) {
	t.Helper()
	root, err := openReleaseRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	lock, id, err := releaseGuard(t.Context(), root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	point := os.Getenv(crashReleasePoint)
	staged, err := installReleaseGeneration(root, id, os.Getenv(crashReleasePrior), releaseTestPair(t, point))
	if err != nil {
		t.Fatal(err)
	}
	switch point {
	case "before":
	case "after":
		if err := publishReleaseSelection(root, staged); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("invalid process death checkpoint %q", point)
	}
	if err := json.NewEncoder(os.Stdout).Encode(staged); err != nil {
		t.Fatal(err)
	}

	// The parent leaves this pipe open until SIGKILL, keeping the real
	// directory lock held without polling or timing the commit.
	var one [1]byte
	_, err = os.Stdin.Read(one[:])
	t.Fatalf("writer did not receive SIGKILL at checkpoint: %v", err)
}

func killReleaseWriter(t *testing.T, root *os.Root, current ReleaseGeneration, point string) ReleaseGeneration {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, executable, "-test.run=^TestReleaseSelectionSurvivesWriterDeath$")
	child.Env = append(os.Environ(), crashReleaseRoot+"="+root.Name(),
		crashReleasePrior+"="+current.GenerationSHA256, crashReleasePoint+"="+point, "TMPDIR="+t.TempDir())
	var stderr bytes.Buffer
	child.Stderr = &stderr
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			child.Process.Kill()
			child.Wait()
		}
	}()
	var generation ReleaseGeneration
	ready := make(chan error, 1)
	go func() { ready <- json.NewDecoder(out).Decode(&generation) }()
	select {
	case err := <-ready:
		if err != nil {
			child.Process.Kill()
			child.Wait()
			waited = true
			t.Fatalf("writer failed before checkpoint %s: %v\n%s", point, err, stderr.Bytes())
		}
	case <-ctx.Done():
		t.Fatalf("writer did not reach checkpoint %s: %v", point, ctx.Err())
	}
	if !contracts.IsDigest(generation.GenerationSHA256) ||
		generation.PriorGenerationSHA256 != current.GenerationSHA256 {
		t.Fatalf("writer returned unexpected generation: %+v", generation)
	}
	requireReleaseError(t, contracts.CodeConflict, func() error {
		lock, _, err := releaseGuard(ctx, root, true)
		if lock != nil {
			lock.Close()
		}
		return err
	})
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	err = child.Wait()
	waited = true
	if !errors.As(err, &exit) {
		t.Fatalf("expected killed writer at checkpoint %s, got %v", point, err)
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("unexpected writer termination at checkpoint %s: %v\n%s", point, status, stderr.Bytes())
	}
	lock, id, err := releaseGuard(ctx, root, true)
	if err != nil {
		t.Fatalf("could not reacquire release lock after writer death at %s: %v", point, err)
	}
	defer lock.Close()
	if id != current.InstallationID {
		t.Fatalf("release lock identity changed after writer death: %s", id)
	}
	return generation
}
