package control

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReleaseSelectionRetainsHistoryAndChangesGenerationOnRollback(t *testing.T) {
	root := releaseTestRoot(t)
	id := contracts.SHA256([]byte("installation"))
	original := releaseTestPair(t, "first")
	first, err := initializeRelease(root, id, original)
	if err != nil {
		t.Fatal(err)
	}
	lock, observed, err := releaseGuard(t.Context(), root, false)
	if err != nil || observed != id {
		t.Fatalf("could not pin release: %s, %v", observed, err)
	}
	defer lock.Close()
	// Replacing a copied marker never changes the directory's lock identity.
	if err := createReleaseFile(root, ".marker", 0o400, []byte(id)); err != nil {
		t.Fatal(err)
	}
	if err := root.Rename(".marker", releaseMarker); err != nil {
		t.Fatal(err)
	}
	requireReleaseError(t, contracts.CodeConflict, func() error {
		_, _, err := releaseGuard(t.Context(), root, true)
		return err
	})
	other, _, err := releaseGuard(t.Context(), root, false)
	if err != nil {
		t.Fatal(err)
	}
	other.Close()
	lock.Close()

	lock, _, err = releaseGuard(t.Context(), root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	staged, err := installReleaseGeneration(root, id, first.GenerationSHA256, releaseTestPair(t, "second"))
	if err != nil {
		t.Fatal(err)
	}
	assertSelectedRelease(t, root, first.GenerationSHA256)
	_, err = retainedRelease(t.Context(), root, first, staged.GenerationSHA256)
	requireReleaseError(t, contracts.CodeConflict, func() error { return err })

	if err := publishReleaseSelection(root, staged); err != nil {
		t.Fatal(err)
	}
	assertSelectedRelease(t, root, staged.GenerationSHA256)
	if retained, err := retainedRelease(t.Context(), root, staged, first.GenerationSHA256); err != nil || retained != first {
		t.Fatalf("initial release not retained exactly: %+v, %v", retained, err)
	}
	rollback, err := installReleaseGeneration(root, id, staged.GenerationSHA256, original)
	if err != nil {
		t.Fatal(err)
	}
	if rollback.GenerationSHA256 == first.GenerationSHA256 || rollback.GenerationSHA256 == staged.GenerationSHA256 ||
		rollback.FactorySHA256 != first.FactorySHA256 || rollback.FactoryDSHA256 != first.FactoryDSHA256 {
		t.Fatalf("rollback did not select retained bytes in a new generation: %+v", rollback)
	}
	if err := publishReleaseSelection(root, rollback); err != nil {
		t.Fatal(err)
	}
	assertSelectedRelease(t, root, rollback.GenerationSHA256)
}

func TestReleaseLauncherResolvesExternalAndNestedSymlinks(t *testing.T) {
	root := releaseTestRoot(t)
	generation := contracts.SHA256([]byte("launcher fixture"))
	targetPath := releaseDir + "/" + generation
	for _, path := range []string{"bin", releaseDir, targetPath} {
		if err := root.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.Symlink("releases/"+generation, releaseCurrent); err != nil {
		t.Fatal(err)
	}
	program := "factoryd"
	if err := createReleaseFile(root, "bin/"+program, 0o500, releaseLauncher(program)); err != nil {
		t.Fatal(err)
	}
	executable := releaseBinaryPath(root.Name(), generation, program)
	payload := []byte("#!/bin/sh\nprintf '%s\\n' \"$0\" \"$1\" \"$PATH\"\n")
	if err := createReleaseFile(root, targetPath+"/"+program+"-v2", 0o500, payload); err != nil {
		t.Fatal(err)
	}

	external := t.TempDir()
	if err := os.Mkdir(filepath.Join(external, "links with spaces"), 0o700); err != nil {
		t.Fatal(err)
	}
	direct := filepath.Join(external, "links with spaces", "direct")
	if err := os.Symlink(filepath.Join(root.Name(), "bin", program), direct); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(external, "nested")
	if err := os.Symlink("links with spaces/direct", nested); err != nil {
		t.Fatal(err)
	}
	poison := t.TempDir()
	if err := os.WriteFile(filepath.Join(poison, "realpath"), []byte("#!/bin/sh\nexit 91\n"), 0o500); err != nil {
		t.Fatal(err)
	}
	callerPath := poison + ":/usr/bin:/bin"
	for _, invocation := range []string{direct, nested, "./nested"} {
		cmd := exec.CommandContext(t.Context(), invocation, "user argument")
		cmd.Dir = external
		cmd.Env = append(os.Environ(), "PATH="+callerPath)
		out, err := cmd.CombinedOutput()
		expected := executable + "\nuser argument\n" + callerPath + "\n"
		if err != nil || string(out) != expected {
			t.Fatalf("launcher %q did not run the immutable target with caller args and PATH: %q, %v", invocation, out, err)
		}
	}
}

func TestReleaseLayoutRejectsMissingMetadataWithoutLegacyFallback(t *testing.T) {
	root := releaseTestRoot(t)
	id := contracts.SHA256([]byte("installation"))
	if _, err := initializeRelease(root, id, releaseTestPair(t, "initial")); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove(releaseMarker); err != nil {
		t.Fatal(err)
	}
	_, err := ReadRelease(t.Context(), root.Name())
	requireReleaseError(t, contracts.CodeUnknown, func() error { return err })
	if err := root.Remove(releaseCurrent); err != nil {
		t.Fatal(err)
	}
	if err := root.RemoveAll(releaseDir); err != nil {
		t.Fatal(err)
	}
	_, err = ReadRelease(t.Context(), root.Name())
	requireReleaseError(t, contracts.CodeUnknown, func() error { return err })

	legacy := releaseTestRoot(t)
	if err := legacy.Mkdir("bin", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, program := range []string{"factory", "factoryd"} {
		target := program + "-" + id + "-" + contracts.SHA256([]byte(program))
		if err := legacy.Symlink(target, "bin/"+program); err != nil {
			t.Fatal(err)
		}
	}
	_, err = ReadRelease(t.Context(), legacy.Name())
	requireReleaseError(t, contracts.CodeInvalid, func() error { return err })
}

func assertSelectedRelease(t *testing.T, root *os.Root, generation string) {
	t.Helper()
	target, err := root.Readlink(releaseCurrent)
	if err != nil || target != "releases/"+generation {
		t.Fatalf("wrong selection: %q, %v", target, err)
	}
}

func releaseTestRoot(t *testing.T) *os.Root {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(canonical, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := privateInstallRoot(canonical)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func releaseTestPair(t *testing.T, tag string) releasePair {
	t.Helper()
	snapshot := func(name string) releaseSnapshot {
		content := []byte(tag + "-" + name)
		f, err := os.CreateTemp(t.TempDir(), name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		if _, err := f.Write(content); err != nil {
			t.Fatal(err)
		}
		return releaseSnapshot{file: f, size: int64(len(content)), sha256: contracts.SHA256(content)}
	}
	return releasePair{cli: snapshot("factory"), daemon: snapshot("factoryd")}
}

func requireReleaseError(t *testing.T, want string, check func() error) {
	t.Helper()
	err := check()
	var coded *contracts.Error
	if !errors.As(err, &coded) || coded.Code != want {
		t.Fatalf("want %q, got %v", want, err)
	}
}
