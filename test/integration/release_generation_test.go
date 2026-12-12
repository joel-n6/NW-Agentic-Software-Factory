//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"google.golang.org/protobuf/proto"
)

type releaseBuild struct {
	revision, factory, daemon, factorySHA, daemonSHA string
}

type releaseStatus struct {
	InstallationID string `json:"installation_id"`
	Generation     string `json:"generation_sha256"`
	Prior          string `json:"prior_generation_sha256"`
	Revision       string `json:"revision"`
	FactorySHA     string `json:"factory_sha256"`
	DaemonSHA      string `json:"factoryd_sha256"`
}

func TestInstalledReleaseGeneration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 135*time.Second)
	defer cancel()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	var first, second releaseBuild
	if hasReleaseInput(os.LookupEnv) {
		first = verifiedReleaseInput(t, "FACTORY_PREVIOUS_RELEASE")
		second = verifiedReleaseInput(t, "FACTORY_CANDIDATE_RELEASE")
		if first.revision == second.revision {
			t.Fatal("upgrade requires distinct releases")
		}
	} else {
		first, second = buildFixtureReleases(t, ctx, repo, work)
	}
	installation := filepath.Join(work, "installation")
	if err := os.Mkdir(installation, 0o700); err != nil {
		t.Fatal(err)
	}
	install := decode[struct {
		ID         string `json:"installation_id"`
		Factory    string `json:"factory"`
		Daemon     string `json:"factoryd"`
		Generation string `json:"generation_sha256"`
	}](t, command(t, work, first.factory, "install", "--root", installation, "--factoryd", first.daemon))
	cli, daemon := install.Factory, install.Daemon
	active := func() releaseStatus {
		t.Helper()
		return decode[releaseStatus](t, command(t, work, cli, "release", "status", "--root", installation))
	}
	verifyRelease := func(got releaseStatus, build releaseBuild, prior string) {
		t.Helper()
		if got.InstallationID != install.ID || !contracts.IsDigest(got.Generation) || got.Prior != prior ||
			got.Revision != build.revision || got.FactorySHA != build.factorySHA || got.DaemonSHA != build.daemonSHA {
			t.Fatalf("unexpected release readback for %s: %+v", build.revision, got)
		}
	}
	initial := active()
	verifyRelease(initial, first, "")
	if initial.Generation != install.Generation {
		t.Fatal("install did not report the active release generation")
	}
	oldFactory := installedFixtureProgram(t, installation, first.factorySHA)
	oldDaemon := installedFixtureProgram(t, installation, first.daemonSHA)
	activate := func(expect string, build releaseBuild) []string {
		return []string{"release", "activate", "--root", installation, "--expect-generation", expect,
			"--factory", build.factory, "--factoryd", build.daemon,
			"--factory-sha256", build.factorySHA, "--factoryd-sha256", build.daemonSHA}
	}
	mixed := second
	mixed.daemon, mixed.daemonSHA = first.daemon, first.daemonSHA
	reject(t, work, contracts.CodeInvalid, cli, activate(initial.Generation, mixed)...)
	wrongHash := second
	wrongHash.factorySHA = first.factorySHA
	reject(t, work, contracts.CodeConflict, cli, activate(initial.Generation, wrongHash)...)
	if active() != initial {
		t.Fatal("a rejected pair or digest changed the active generation")
	}

	ports := chooseTemporalFixturePorts(t)
	port := ports.grpc
	address := net.JoinHostPort("127.0.0.1", port)
	server := startTemporal(t, ctx, repo, filepath.Join(work, "temporal"), ports)
	c := dial(t, ctx, address)
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	pair := decode[fixture.Pair](t, command(t, work, cli, "fixture", "--dir", filepath.Join(work, "projects"),
		"--object-format", "sha256", "--project-mode", "separate", "--port", port))
	if len(pair.Repositories) != 2 {
		t.Fatalf("expected two enrolled targets, got %d", len(pair.Repositories))
	}
	targets := pair.Repositories
	if read[contracts.Enrollment](t, targets[0].Enrollment).Scope.ProjectID ==
		read[contracts.Enrollment](t, targets[1].Enrollment).Scope.ProjectID {
		t.Fatal("release fixture requires distinct projects")
	}
	assertInstalledOperatorPinsRelease(t, ctx, work, cli, second.factory, activate(initial.Generation, second), targets[0].Manifest)
	scope := func(target fixture.Target) []string {
		return []string{"--enrollment", target.Enrollment, "--receipt", target.Receipt}
	}
	task := func(operation string, target fixture.Target) []string {
		return append(append([]string{operation}, scope(target)...), "--manifest", target.Manifest)
	}
	newTask := func(target fixture.Target, name string) fixture.Target {
		manifest := read[contracts.Manifest](t, target.Manifest)
		manifest.TaskID, manifest.SubmissionID, manifest.DelaySeconds = name, name, 0
		target.Manifest = filepath.Join(work, name+".json")
		write(t, target.Manifest, manifest)
		return target
	}
	poll := func(target fixture.Target) *process {
		return start(t, ctx, work, daemon, "--enrollment", target.Enrollment)
	}
	evidence := func(target fixture.Target) contracts.EvidenceDocument {
		t.Helper()
		return decode[contracts.EvidenceDocument](t, command(t, work, cli, task("evidence", target)...))
	}
	complete := func(target fixture.Target) contracts.EvidenceDocument {
		t.Helper()
		started := decode[contracts.Admission](t, command(t, work, cli, task("submit", target)...))
		var status contracts.Admission
		until(t, ctx, 15*time.Second, "the installed poller to complete a fixture task", func() bool {
			status = decode[contracts.Admission](t, command(t, work, cli, task("status", target)...))
			return status.State == "SUCCEEDED" && status.Artifact != nil
		})
		result := evidence(target)
		if result.Run != started.Run || result.Run != status.Run || result.RequestDigest != status.RequestDigest {
			t.Fatalf("completed work lost its admitted run: %+v", result)
		}
		return result
	}
	pollers := make([]*process, len(targets))
	original := make([]contracts.EvidenceDocument, len(targets))
	originalHistories := make([]*historypb.History, len(targets))
	owned := []string{filepath.Join(installation, "writable-ownership.json"), filepath.Join(installation, "writable-ownership.lock")}
	for index, target := range targets {
		claim := decode[contracts.EnrollmentReceipt](t, command(t, work, cli, append([]string{"enroll"}, scope(target)...)...))
		if claim.State != "ACTIVE" || claim.InstallationID != install.ID {
			t.Fatalf("installed enrollment did not retain the original ID: %+v", claim)
		}
		owned = append(owned, target.Receipt)
		pollers[index] = poll(target)
		targets[index] = newTask(target, fmt.Sprintf("before-release-%d", index))
		original[index] = complete(targets[index])
		originalHistories[index] = history(t, ctx, c, original[index].Run)
	}
	witness := make(map[string]string, len(owned))
	for _, path := range owned {
		witness[path] = fixtureFileSHA(t, path)
	}
	assertOwnership := func() {
		t.Helper()
		for path, sha := range witness {
			if fixtureFileSHA(t, path) != sha {
				t.Fatalf("release transition changed enrollment ownership file %s", filepath.Base(path))
			}
		}
	}
	// A separate real project poller must continue to fence the whole installation.
	reject(t, work, contracts.CodeConflict, cli, activate(initial.Generation, second)...)
	pollers[0].stop(t, syscall.SIGTERM)
	reject(t, work, contracts.CodeConflict, cli, activate(initial.Generation, second)...)
	if active() != initial {
		t.Fatal("an activation while polling changed the active generation")
	}
	pendingTask := newTask(targets[1], "pending-during-upgrade")
	delayed := read[contracts.Manifest](t, pendingTask.Manifest)
	delayed.DelaySeconds = 8
	write(t, pendingTask.Manifest, delayed)
	pending := decode[contracts.Admission](t, command(t, work, cli, task("submit", pendingTask)...))
	if pending.State == "SUCCEEDED" {
		t.Fatal("expected pending work before stopping the poller")
	}
	pollers[1].stop(t, syscall.SIGTERM)
	// An idempotent submit can also return an already completed run.
	// Observe the exact execution while neither generation is polling.
	execution, err := c.DescribeWorkflowExecution(ctx, pending.Run.WorkflowID, pending.Run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	info := execution.GetWorkflowExecutionInfo()
	if info.GetExecution().GetRunId() != pending.Run.RunID || info.GetStatus() != enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING {
		t.Fatalf("expected pending execution after old poller stopped, got %v", info.GetStatus())
	}
	t.Log("confirmed pending execution after old poller stopped")
	// A stale CAS can never be mistaken for the successful operator's
	// transition, even when two operators choose the same trusted build.
	type attempt struct {
		output []byte
		err    error
	}
	done := make(chan attempt, 2)
	for range 2 {
		go func() {
			output, err := invoke(ctx, work, cli, activate(initial.Generation, second)...)
			done <- attempt{output, err}
		}()
	}
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || loser.err == nil {
		t.Fatalf("expected exactly one activation: winner %s (%v), loser %s (%v)", winner.output, winner.err, loser.output, loser.err)
	}
	if rejected := decode[contracts.Error](t, loser.output); rejected.Code != contracts.CodeConflict {
		t.Fatalf("competing activation was refused for the wrong reason: %+v", rejected)
	}
	upgraded := active()
	verifyRelease(upgraded, second, initial.Generation)
	if transition := decode[releaseStatus](t, winner.output); transition != upgraded || upgraded.Generation == initial.Generation {
		t.Fatalf("upgrade did not advance exactly one generation: transition %+v active %+v", transition, upgraded)
	}
	assertOwnership()
	nextTask := newTask(targets[0], "after-upgrade")
	reject(t, work, contracts.CodeConflict, oldFactory, task("submit", nextTask)...)
	daemonCtx, stopDaemon := context.WithTimeout(ctx, 4*time.Second)
	oldDaemonOutput, oldDaemonErr := invoke(daemonCtx, work, oldDaemon, "--enrollment", targets[1].Enrollment)
	stopDaemon()
	var rejectedDaemon *exec.ExitError
	if !errors.As(oldDaemonErr, &rejectedDaemon) || rejectedDaemon.ExitCode() != 1 ||
		!strings.Contains(string(oldDaemonOutput), "retired release generation") {
		t.Fatalf("old canonical daemon was not refused on startup: %s (%v)", oldDaemonOutput, oldDaemonErr)
	}

	nextPoller := poll(nextTask)
	peerPoller := poll(targets[1])
	resumed := complete(pendingTask)
	if resumed.Run != pending.Run || resumed.RequestDigest != pending.RequestDigest {
		t.Fatal("upgrade repeated or changed pending work")
	}
	next := complete(nextTask)
	closedPending := history(t, ctx, c, resumed.Run)
	closedBeforeRollback := history(t, ctx, c, next.Run)
	for index, target := range targets {
		if !reflect.DeepEqual(evidence(target), original[index]) ||
			!proto.Equal(history(t, ctx, c, original[index].Run), originalHistories[index]) {
			t.Fatal("upgrade changed original evidence or history")
		}
	}
	rollback := []string{"release", "rollback", "--root", installation, "--expect-generation", upgraded.Generation,
		"--to-generation", initial.Generation}
	reject(t, work, contracts.CodeConflict, cli, rollback...)
	peerPoller.stop(t, syscall.SIGTERM)
	// The OS must release an idle poller's lease on abrupt process exit too.
	nextPoller.stop(t, syscall.SIGKILL)
	reverted := decode[releaseStatus](t, command(t, work, cli, rollback...))
	verifyRelease(reverted, first, upgraded.Generation)
	if reverted.Generation == initial.Generation || reverted.Generation == upgraded.Generation || active() != reverted {
		t.Fatal("rollback did not activate the retained binaries as a new generation")
	}
	reject(t, work, contracts.CodeConflict, cli, rollback...)
	for index, target := range targets {
		pollers[index] = poll(target)
	}
	if !reflect.DeepEqual(evidence(pendingTask), resumed) || !proto.Equal(history(t, ctx, c, resumed.Run), closedPending) {
		t.Fatal("rollback changed resumed work")
	}
	if !reflect.DeepEqual(evidence(nextTask), next) || !proto.Equal(history(t, ctx, c, next.Run), closedBeforeRollback) {
		t.Fatal("rollback changed the completed run or history from the newer release")
	}
	for index, target := range targets {
		if !reflect.DeepEqual(evidence(target), original[index]) ||
			!proto.Equal(history(t, ctx, c, original[index].Run), originalHistories[index]) {
			t.Fatal("rollback changed original evidence or history")
		}
		complete(newTask(target, fmt.Sprintf("after-rollback-%d", index)))
		pollers[index].stop(t, syscall.SIGTERM)
	}
	assertOwnership()
	server.stop(t, syscall.SIGTERM)
	t.Logf("verified initial %s, upgrade %s and rollback %s across two projects",
		initial.Generation, upgraded.Generation, reverted.Generation)
}

// Use only private extractions of independently attested archives. Check the
// approved binaries and their embedded revision before executing either pair.
func hasReleaseInput(lookup func(string) (string, bool)) bool {
	for _, prefix := range []string{"FACTORY_PREVIOUS_RELEASE", "FACTORY_CANDIDATE_RELEASE"} {
		for _, suffix := range []string{"", "_REVISION", "_FACTORY_SHA256", "_FACTORYD_SHA256"} {
			if _, ok := lookup(prefix + suffix); ok {
				return true
			}
		}
	}
	return false
}

func TestReleaseInputSelection(t *testing.T) {
	for _, key := range []string{"", "FACTORY_PREVIOUS_RELEASE_REVISION", "FACTORY_CANDIDATE_RELEASE_FACTORYD_SHA256", "FACTORY_CANDIDATE_RELEASE", "FACTORY_PREVIOUS_RELEASE_FACTORY_SHA256"} {
		if hasReleaseInput(func(k string) (string, bool) { return "", k == key }) != (key != "") {
			t.Fatalf("incorrect selection for %q", key)
		}
	}
}

func verifiedReleaseInput(t *testing.T, key string) releaseBuild {
	t.Helper()
	root, revision := os.Getenv(key), os.Getenv(key+"_REVISION")
	if !filepath.IsAbs(root) || revision == "" {
		t.Fatalf("missing %s directory or revision", key)
	}
	check := func(name string) (string, string) {
		path := filepath.Join(root, "bin", name)
		digest := fixtureFileSHA(t, path)
		if digest != os.Getenv(key+"_"+strings.ToUpper(name)+"_SHA256") {
			t.Fatalf("%s %s differs from verified archive", key, name)
		}
		info, err := buildinfo.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		stamp := map[string]string{}
		for _, setting := range info.Settings {
			stamp[setting.Key] = setting.Value
		}
		if stamp["vcs"] != "git" || stamp["vcs.modified"] != "false" || stamp["vcs.revision"] != revision {
			t.Fatalf("unexpected %s %s source", key, name)
		}
		return path, digest
	}
	factory, cliHash := check("factory")
	daemon, daemonHash := check("factoryd")
	t.Logf("%s revision %s factory %s factoryd %s", key, revision, cliHash, daemonHash)
	return releaseBuild{revision, factory, daemon, cliHash, daemonHash}
}

func buildFixtureReleases(t *testing.T, ctx context.Context, repo, work string) (releaseBuild, releaseBuild) {
	t.Helper()
	source := filepath.Join(work, "source")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	// Take only the Go module inputs from the working checkout, then create
	// two clean local commits. Go embeds the real Git identity into each pair.
	paths := command(t, repo, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard",
		"--", "go.mod", "go.sum", "cmd", "internal")
	for _, rel := range bytes.Split(bytes.TrimSuffix(paths, []byte{0}), []byte{0}) {
		path := string(rel)
		if !filepath.IsLocal(path) {
			t.Fatalf("source enumeration returned a nonlocal path %q", path)
		}
		input := filepath.Join(repo, path)
		stat, err := os.Lstat(input)
		if errors.Is(err, os.ErrNotExist) {
			continue // The working checkout deleted this index entry.
		}
		if err != nil || !stat.Mode().IsRegular() {
			t.Fatalf("cannot snapshot release input %s: %v", path, err)
		}
		data, err := os.ReadFile(input)
		if err != nil {
			t.Fatal(err)
		}
		output := filepath.Join(source, path)
		if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(output, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	command(t, source, "git", "init", "--quiet", "--object-format=sha256", "--template=")
	build := func(label string) releaseBuild {
		t.Helper()
		if err := os.WriteFile(filepath.Join(source, "fixture-release.txt"), []byte(label+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		command(t, source, "git", "add", "--", ".")
		command(t, source, "git", "-c", "user.name=Factory Fixture", "-c", "user.email=factory-fixture@example.test",
			"-c", "core.hooksPath=/dev/null", "commit", "--quiet", "--no-gpg-sign", "-m", "Fixture release "+label)
		revision := strings.TrimSpace(string(command(t, source, "git", "rev-parse", "--verify", "HEAD^{commit}")))
		dir := filepath.Join(work, label)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		// A cold compilation can take longer than an individual CLI operation.
		// Both builds share the deadline of the complete upgrade and rollback test.
		output, err := invoke(ctx, source, "go", "build", "-trimpath", "-buildvcs=true", "-o", dir, "./cmd/factory", "./cmd/factoryd")
		if err != nil {
			t.Fatalf("build fixture release %s: %v: %s", label, err, output)
		}
		factory, daemon := filepath.Join(dir, "factory"), filepath.Join(dir, "factoryd")
		for _, path := range []string{factory, daemon} {
			info, err := buildinfo.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			stamp := map[string]string{}
			for _, item := range info.Settings {
				stamp[item.Key] = item.Value
			}
			if stamp["vcs"] != "git" || stamp["vcs.revision"] != revision || stamp["vcs.modified"] != "false" {
				t.Fatalf("fixture release %s has incomplete clean-source provenance: %v", label, stamp)
			}
		}
		return releaseBuild{revision, factory, daemon, fixtureFileSHA(t, factory), fixtureFileSHA(t, daemon)}
	}
	first, second := build("a"), build("b")
	if first.revision == second.revision || first.factorySHA == second.factorySHA || first.daemonSHA == second.daemonSHA {
		t.Fatal("fixture release builds did not yield distinct stamped binaries")
	}
	return first, second
}

func fixtureFileSHA(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func installedFixtureProgram(t *testing.T, root, digest string) string {
	t.Helper()
	var match string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && entry.Type().IsRegular() && fixtureFileSHA(t, path) == digest {
			match = path
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil || match == "" {
		t.Fatalf("retained executable with digest %s not found: %v", digest, err)
	}
	return match
}
