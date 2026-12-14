package control

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestInstalledOwnershipRetainsIntentAndRejectsPartialRestore(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	i := &Installation{root: root, ID: contracts.SHA256([]byte("test installation"))}
	dir, err := privateInstallRoot(i.root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	lock, err := dir.OpenFile(registryLock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	saveErr := saveRegistry(dir, lock, ownershipRegistry{contracts.Version, i.ID, []repositoryOwner{}})
	if err := errors.Join(saveErr, lock.Close()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, registryName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	pair := testRepositories(t)
	a, err := LoadEnrollment(pair.Repositories[0].Enrollment)
	if err != nil {
		t.Fatal(err)
	}
	_, err = i.own(t.Context(), a, "test-namespace", false)
	expectCode(t, err, contracts.CodeMissingLineage)
	fresh, err := i.own(t.Context(), a, "test-namespace", true)
	if !fresh || err != nil {
		t.Fatalf("initial owner was not reserved: fresh=%t, %v", fresh, err)
	}

	// An interrupted launch may have persisted ownership but no bootstrap
	// intent. A different receipt path cannot turn uncertainty into permission.
	c := &Controller{enrollment: a, namespaceID: "test-namespace", installation: i, now: time.Now}
	attempt := filepath.Join(t.TempDir(), "attempt.json")
	_, err = c.Init(t.Context(), attempt)
	expectCode(t, err, contracts.CodeMissingLineage)
	if _, err := os.Lstat(attempt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unconfirmed ownership created a replacement receipt: %v", err)
	}
	if _, err := i.own(t.Context(), a, "different-namespace", true); err == nil {
		t.Fatal("different namespace accepted the original installation ownership")
	}

	// A valid JSON snapshot predating admission cannot replace the current
	// commit by itself. The separate lock witness still expects the owner.
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := LoadEnrollment(pair.Repositories[1].Enrollment)
	if err != nil {
		t.Fatal(err)
	}
	b.RepositoryPath = a.RepositoryPath
	_, err = i.own(t.Context(), b, "test-namespace", true)
	expectCode(t, err, contracts.CodeMissingLineage)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, err = i.own(t.Context(), a, "test-namespace", true)
	expectCode(t, err, contracts.CodeMissingLineage)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing registry was silently initialized: %v", err)
	}
	called := false
	activity := ownedActivity(c, func(_ context.Context, input string) (string, error) {
		called = true
		return input, nil
	})
	_, err = activity(t.Context(), "would create fresh evidence")
	expectCode(t, err, contracts.CodeMissingLineage)
	if called {
		t.Fatal("installed poller performed a fresh activity after ownership disappeared")
	}
}

func TestLegacyReceiptAndHistoryCannotUseInstalledEnrollment(t *testing.T) {
	c, _ := testController(t)
	installationID := contracts.SHA256([]byte("test installation"))
	digest, err := contracts.Digest(c.enrollment)
	if err != nil {
		t.Fatal(err)
	}
	receipt := contracts.EnrollmentReceipt{SchemaVersion: contracts.Version, EnrollmentDigest: digest,
		NamespaceID: c.namespaceID, InstallationID: installationID, WorkflowID: c.enrollment.WorkflowID(),
		RunID: fixtureRunID, State: "ACTIVE"}
	expectCode(t, c.checkReceipt(receipt, false), contracts.CodeConflict)

	// Even if a caller drops the local field, independent Temporal history
	// still contains the installation pin and the legacy verifier rejects it.
	c.client = &bootstrapClient{t: t, enrollment: c.enrollment, namespaceID: c.namespaceID,
		installationID: installationID, hasHistory: true}
	receipt.InstallationID = ""
	_, err = c.verifyEnrollment(t.Context(), receipt)
	expectCode(t, err, contracts.CodeConflict)
}

func TestInstallRejectsUnrelatedExecutableBeforeWritingState(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_, err = Install(t.Context(), root, executable)
	expectCode(t, err, contracts.CodeInvalid)
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 0 {
		t.Fatalf("incompatible daemon initialized private state: %v, %v", files, err)
	}
}

func TestInstallRejectsCrossPlatformDaemonBeforeWritingState(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	target := "linux"
	if runtime.GOOS == target {
		target = "darwin"
	}
	daemon := filepath.Join(t.TempDir(), "factoryd")
	// Build the real command and check its metadata without executing it.
	build := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-o", daemon, "./cmd/factoryd")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "GOOS="+target, "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("cross-compile factoryd for %s/%s: %v\n%s", target, runtime.GOARCH, err, output)
	}

	_, err = Install(t.Context(), root, daemon)
	expectCode(t, err, contracts.CodeInvalid)
	if !strings.Contains(err.Error(), "targets a different host platform") {
		t.Fatalf("installer did not report the platform mismatch: %v", err)
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 0 {
		t.Fatalf("cross-platform daemon initialized private state: %v, %v", files, err)
	}
}

func TestInstallPairBuildMetadata(t *testing.T) {
	build := func(stamped bool) *debug.BuildInfo {
		info := &debug.BuildInfo{
			GoVersion: runtime.Version(),
			Main:      debug.Module{Path: factoryModule, Version: "(devel)"},
			Settings:  []debug.BuildSetting{{Key: "GOOS", Value: runtime.GOOS}, {Key: "GOARCH", Value: runtime.GOARCH}},
		}
		if stamped {
			info.Settings = append(info.Settings, debug.BuildSetting{Key: "vcs", Value: "git"},
				debug.BuildSetting{Key: "vcs.revision", Value: "ab1234"},
				debug.BuildSetting{Key: "vcs.time", Value: "2026-12-02T00:00:00Z"},
				debug.BuildSetting{Key: "vcs.modified", Value: "false"})
		}
		return info
	}
	set := func(info *debug.BuildInfo, key, value string) {
		for i := range info.Settings {
			if info.Settings[i].Key == key {
				info.Settings[i].Value = value
				return
			}
		}
		t.Fatalf("fixture setting %q missing", key)
	}
	for _, tt := range []struct {
		name        string
		cli, daemon bool
		modify      func(a, b *debug.BuildInfo)
		accepted    bool
		revision    string
	}{
		{name: "same stamped", cli: true, daemon: true, accepted: true, revision: "ab1234"},
		{name: "same unstamped", accepted: true},
		{name: "one unstamped", cli: true},
		{name: "different revision", cli: true, daemon: true, modify: func(_, b *debug.BuildInfo) {
			set(b, "vcs.revision", "beef21")
		}},
		{name: "different modification status", cli: true, daemon: true, modify: func(_, b *debug.BuildInfo) {
			set(b, "vcs.modified", "true")
		}},
		{name: "matching modified checkouts", cli: true, daemon: true, accepted: true, modify: func(a, b *debug.BuildInfo) {
			set(a, "vcs.modified", "true")
			set(b, "vcs.modified", "true")
		}},
		{name: "incomplete stamp", cli: true, daemon: true, modify: func(a, b *debug.BuildInfo) {
			set(a, "vcs.revision", "")
			set(b, "vcs.revision", "")
		}},
		{name: "empty stamp key present", modify: func(a, b *debug.BuildInfo) {
			for _, info := range []*debug.BuildInfo{a, b} {
				info.Settings = append(info.Settings, debug.BuildSetting{Key: "vcs", Value: ""})
			}
		}},
		{name: "missing commit time", cli: true, daemon: true, modify: func(a, b *debug.BuildInfo) {
			for _, info := range []*debug.BuildInfo{a, b} {
				set(info, "vcs.time", "")
			}
		}},
		{name: "invalid commit time", cli: true, daemon: true, modify: func(a, b *debug.BuildInfo) {
			for _, info := range []*debug.BuildInfo{a, b} {
				set(info, "vcs.time", "not-a-timestamp")
			}
		}},
		{name: "invalid Git revision", cli: true, daemon: true, modify: func(a, b *debug.BuildInfo) {
			for _, info := range []*debug.BuildInfo{a, b} {
				set(info, "vcs.revision", "not-a-git-revision")
			}
		}},
		{name: "different Go version", modify: func(_, b *debug.BuildInfo) {
			b.GoVersion = "different-go"
		}},
		{name: "different main module version", modify: func(_, b *debug.BuildInfo) {
			b.Main.Version = "v1.0.0"
		}},
		{name: "wrong CLI platform", modify: func(a, _ *debug.BuildInfo) {
			set(a, "GOARCH", "other-architecture")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cli, daemon := build(tt.cli), build(tt.daemon)
			if tt.modify != nil {
				tt.modify(cli, daemon)
			}
			err := verifyInstallPair(cli, daemon)
			if tt.accepted {
				if err != nil {
					t.Fatal(err)
				}
				if revision := cleanReleaseRevision(cli); revision != tt.revision {
					t.Fatalf("release revision = %q, expected %q", revision, tt.revision)
				}
				return
			}
			expectCode(t, err, contracts.CodeInvalid)
		})
	}
}

func TestRepositoryRemount(t *testing.T) {
	owner := repositoryOwner{Target: repositoryIdentity{CommonDir: "/a/.git", Device: 1, Inode: 10, APFS: contracts.SHA256([]byte("first"))}, NamespaceID: "original"}
	registry := ownershipRegistry{Owners: []repositoryOwner{owner}}
	fresh := owner
	fresh.Target.Device++
	if ok, err := registry.matchesOwner(fresh); err != nil || !ok {
		t.Fatal("remount rejected", err)
	}
	for _, edit := range []func(*repositoryOwner){
		func(o *repositoryOwner) { o.Target.APFS = "" },
		func(o *repositoryOwner) { o.Target.APFS = contracts.SHA256([]byte("replacement")) },
		func(o *repositoryOwner) { o.Target.Inode++ },
		func(o *repositoryOwner) { o.NamespaceID = "other" },
		func(o *repositoryOwner) { o.Scope.ProjectID = "other"; o.Target.CommonDir = "/alias" },
		func(o *repositoryOwner) { o.EnrollmentDigest = "other" },
	} {
		changed := fresh
		edit(&changed)
		if ok, err := registry.matchesOwner(changed); ok || err == nil {
			t.Fatal("accepted conflicting identity")
		}
	}
	registry.Owners[0].Target.APFS = ""
	if ok, err := registry.matchesOwner(fresh); ok || err == nil {
		t.Fatal("rebound unmatched legacy claim")
	}
	if ok, err := registry.matchesOwner(owner); !ok || err != nil {
		t.Fatal("unchanged legacy claim rejected")
	}
}
