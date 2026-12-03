//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
)

func TestInstalledOwnership(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Second)
	defer stop()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	raw := filepath.Join(work, "factory")
	rawDaemon := filepath.Join(work, "factoryd")
	for _, path := range []string{raw, rawDaemon} {
		command(t, repo, "go", "build", "-buildvcs=true", "-o", path, "./cmd/"+filepath.Base(path))
	}
	installation := filepath.Join(work, "installation")
	if err := os.Mkdir(installation, 0o700); err != nil {
		t.Fatal(err)
	}
	unstampedDaemon := filepath.Join(work, "unstamped-factoryd")
	command(t, repo, "go", "build", "-buildvcs=false", "-o", unstampedDaemon, "./cmd/factoryd")
	reject(t, work, contracts.CodeInvalid, raw, "install", "--root", installation, "--factoryd", unstampedDaemon)
	if contents, err := os.ReadDir(installation); err != nil || len(contents) != 0 {
		t.Fatalf("mixed CLI and daemon initialized the installation: %v, %v", contents, err)
	}
	type installed struct {
		ID      string `json:"installation_id"`
		Factory string `json:"factory"`
		Daemon  string `json:"factoryd"`
	}
	bins := decode[installed](t, command(t, work, raw, "install", "--root", installation, "--factoryd", rawDaemon))
	if !contracts.IsDigest(bins.ID) || filepath.Dir(bins.Factory) != filepath.Join(installation, "bin") ||
		filepath.Dir(bins.Daemon) != filepath.Join(installation, "bin") {
		t.Fatalf("invalid installed binaries: %+v", bins)
	}
	port := freePort(t)
	address := net.JoinHostPort("127.0.0.1", port)
	startServer := func() *process {
		return start(t, ctx, repo, filepath.Join(repo, "scripts", "start-temporal.sh"), filepath.Join(work, "temporal"), port)
	}
	server := startServer()
	c := dial(t, ctx, address)

	pair := func(name string) fixture.Pair {
		return decode[fixture.Pair](t, command(t, work, raw, "fixture", "--dir", filepath.Join(work, name),
			"--object-format", "sha256", "--project-mode", "separate", "--port", port))
	}
	first := pair("contenders")
	other := pair("controls")
	a, b := first.Repositories[0], first.Repositories[1]
	disjoint, legacy := other.Repositories[0], other.Repositories[1]
	source := read[contracts.Enrollment](t, a.Enrollment)
	alias := read[contracts.Enrollment](t, b.Enrollment)
	if source.Scope == alias.Scope || source.EpochID == alias.EpochID {
		t.Fatal("the linked worktree contenders must differ in both scope and epoch")
	}
	base := source.BaseRevision
	link, clone := filepath.Join(work, "linked"), filepath.Join(work, "clone")
	command(t, a.Repository, "git", "worktree", "add", "--detach", link, base)
	command(t, work, "git", "clone", "--no-local", a.Repository, clone)
	common := func(path string) string {
		return strings.TrimSpace(string(command(t, path, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")))
	}
	if common(a.Repository) != common(link) || common(a.Repository) == common(clone) {
		t.Fatal("fixture must contain one linked worktree and a genuinely independent clone")
	}
	retarget := func(target fixture.Target, edit func(*contracts.Enrollment)) {
		e := read[contracts.Enrollment](t, target.Enrollment)
		m := read[contracts.Manifest](t, target.Manifest)
		edit(&e)
		m.BaseRevision, m.Scope, m.DelaySeconds = e.BaseRevision, e.Scope, 0
		write(t, target.Enrollment, e)
		write(t, target.Manifest, m)
	}
	retarget(a, func(*contracts.Enrollment) {})
	retarget(b, func(e *contracts.Enrollment) {
		e.RepositoryPath, e.BaseRevision = link, base
	})
	retarget(disjoint, func(e *contracts.Enrollment) {
		e.RepositoryPath, e.BaseRevision = clone, base
		e.Scope = contracts.Scope{ProjectID: "clone-project", RepositoryID: "clone-repo", SourceID: "clone-source"}
	})
	retarget(legacy, func(e *contracts.Enrollment) {
		e.EvidenceRoot, e.TaskQueue = source.EvidenceRoot, source.TaskQueue
		e.Scope = contracts.Scope{ProjectID: "legacy-project", RepositoryID: "legacy-repo", SourceID: "legacy-source"}
	})
	args := func(operation string, target fixture.Target) []string {
		flags := []string{operation, "--enrollment", target.Enrollment, "--receipt", target.Receipt}
		if operation != "enroll" {
			flags = append(flags, "--manifest", target.Manifest)
		}
		return flags
	}
	admit := func(binary, operation string, target fixture.Target) contracts.Admission {
		return decode[contracts.Admission](t, command(t, work, binary, args(operation, target)...))
	}
	finished := func(binary string, target fixture.Target) contracts.Admission {
		t.Helper()
		var result contracts.Admission
		until(t, ctx, 15*time.Second, "credential-free fixture evidence", func() bool {
			result = admit(binary, "status", target)
			return result.State == "SUCCEEDED" && result.Artifact != nil
		})
		return result
	}
	daemon := func(binary string, target fixture.Target) *process {
		return start(t, ctx, work, binary, "--enrollment", target.Enrollment)
	}
	doctor := func(target fixture.Target, ownership string) control.InstalledReadiness {
		t.Helper()
		result := decode[control.InstalledReadiness](t, command(t, work, bins.Factory, "doctor", "--enrollment", target.Enrollment))
		if result.InstallationID != bins.ID || result.Ownership != ownership || result.RegistryIntegrity != "verified" ||
			result.Scope != read[contracts.Enrollment](t, target.Enrollment).Scope || result.BaseRevision != base ||
			!contracts.IsDigest(result.FactorySHA256) || !contracts.IsDigest(result.FactoryDSHA256) ||
			result.NamespaceID == "" || result.RetentionSeconds != int64(contracts.MinRetention/time.Second) ||
			result.DaemonProtocol != control.DaemonInstallationProtocol {
			t.Fatalf("unexpected installed readiness: %+v", result)
		}
		return result
	}
	registryBefore := filepath.Join(installation, "writable-ownership.json")
	lockBefore := filepath.Join(installation, "writable-ownership.lock")
	retainedBytes := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	previous, witness := retainedBytes(registryBefore), retainedBytes(lockBefore)
	reject(t, work, contracts.CodeInvalid, raw, "doctor", "--enrollment", a.Enrollment)
	reject(t, work, contracts.CodeInvalid, bins.Factory, "doctor", "--enrollment", a.Enrollment)
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	readiness := doctor(a, "unclaimed")
	bad := filepath.Join(work, "bad-doctor-input.json")
	local := source
	local.TemporalAddress = net.JoinHostPort("localhost", port)
	write(t, bad, local)
	if got := doctor(fixture.Target{Enrollment: bad}, "unclaimed"); got != readiness {
		t.Fatalf("localhost and numeric loopback observed different readiness: %+v vs %+v", got, readiness)
	}
	absentEvidence := source
	absentEvidence.EvidenceRoot = filepath.Join(work, "absent-doctor-evidence")
	absentEvidence.TaskQueue = contracts.ExpectedTaskQueue(absentEvidence.EvidenceRoot)
	write(t, bad, absentEvidence)
	doctor(fixture.Target{Enrollment: bad}, "unclaimed")
	impostor := source
	impostor.BaseRevision = base[:len(base)-1]
	write(t, bad, impostor)
	reject(t, work, contracts.CodeConflict, bins.Factory, "doctor", "--enrollment", bad)
	impostor = source
	impostor.Namespace = "factory-absent-namespace"
	write(t, bad, impostor)
	reject(t, work, contracts.CodeUnknown, bins.Factory, "doctor", "--enrollment", bad)
	impostor = source
	impostor.TemporalAddress = "192.0.2.1:7233"
	write(t, bad, impostor)
	reject(t, work, contracts.CodeInvalid, bins.Factory, "doctor", "--enrollment", bad)
	daemonBinary, err := filepath.EvalSymlinks(bins.Daemon)
	if err != nil {
		t.Fatal(err)
	}
	held := daemonBinary + ".held"
	if err := os.Rename(daemonBinary, held); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemonBinary, []byte("synthetic changed daemon"), 0o500); err != nil {
		t.Fatal(err)
	}
	reject(t, work, contracts.CodeMissingLineage, bins.Factory, "doctor", "--enrollment", a.Enrollment)
	if err := os.Rename(held, daemonBinary); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockBefore, []byte("synthetic changed witness"), 0o600); err != nil {
		t.Fatal(err)
	}
	reject(t, work, contracts.CodeMissingLineage, bins.Factory, "doctor", "--enrollment", a.Enrollment)
	if err := os.WriteFile(lockBefore, witness, 0o600); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(previous, retainedBytes(registryBefore)) || !bytes.Equal(witness, retainedBytes(lockBefore)) {
		t.Fatal("doctor changed initially empty registry or witness")
	}
	for _, path := range []string{a.Receipt, filepath.Join(source.EvidenceRoot, "enrollments"), absentEvidence.EvidenceRoot} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("doctor initialized enrollment state: %v", err)
		}
	}
	if _, err := c.DescribeWorkflowExecution(ctx, source.WorkflowID(), ""); !isMissing(err) {
		t.Fatalf("doctor created an enrollment workflow: %v", err)
	}
	listed, err := c.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{Namespace: namespace, PageSize: 1})
	if err != nil || len(listed.GetExecutions()) != 0 {
		t.Fatalf("doctor created unexpected workflows: %v", err)
	}
	t.Logf("verified unclaimed installation without writes: schema=%d retention_seconds=%d", readiness.SchemaVersion, readiness.RetentionSeconds)

	rawPoller := daemon(rawDaemon, a)
	command(t, work, raw, args("enroll", legacy)...)
	admit(raw, "submit", legacy)
	legacyResult := finished(raw, legacy)

	type reply struct {
		target fixture.Target
		data   []byte
		err    error
	}
	race := make(chan reply, 2)
	goNow := make(chan struct{})
	for _, target := range []fixture.Target{a, b} {
		go func(target fixture.Target) {
			<-goNow
			data, err := invoke(ctx, work, bins.Factory, args("enroll", target)...)
			race <- reply{target, data, err}
		}(target)
	}
	close(goNow)
	left, right := <-race, <-race
	if left.err != nil {
		left, right = right, left
	}
	if left.err != nil || right.err == nil || decode[contracts.Error](t, right.data).Code != contracts.CodeConflict {
		t.Fatalf("expected one installed owner with a conflict for its alias: %s %s", left.data, right.data)
	}
	winner, loser := left.target, right.target
	doctor(winner, "matching-claim")
	reject(t, work, contracts.CodeConflict, bins.Factory, "doctor", "--enrollment", loser.Enrollment)
	receipt := decode[contracts.EnrollmentReceipt](t, left.data)
	if receipt.State != "ACTIVE" || receipt.InstallationID != bins.ID {
		t.Fatalf("winning owner has no installed lineage: %+v", receipt)
	}
	if _, err := os.Stat(loser.Receipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the losing owner created a receipt")
	}
	losingEnrollment := read[contracts.Enrollment](t, loser.Enrollment)
	if _, err := c.DescribeWorkflowExecution(ctx, losingEnrollment.WorkflowID(), ""); !isMissing(err) {
		t.Fatalf("loser started a workflow or missing lineage could not be checked: %v", err)
	}
	parent := contracts.RunRef{WorkflowID: receipt.WorkflowID, RunID: receipt.RunID}
	pending := make(chan reply, 1)
	go func() {
		data, err := invoke(ctx, work, bins.Factory, args("submit", winner)...)
		pending <- reply{winner, data, err}
	}()
	select {
	case early := <-pending:
		t.Fatalf("installed submit progressed without its daemon: %s (%v)", early.data, early.err)
	case <-time.After(2 * time.Second):
	}
	if count(history(t, ctx, c, parent), enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED) != 0 {
		t.Fatal("an already running raw daemon took an installed workflow task")
	}
	rawPoller.stop(t, syscall.SIGTERM)
	rawPoller = daemon(rawDaemon, a)
	if result := finished(raw, legacy); result.Run != legacyResult.Run {
		t.Fatal("legacy daemon restart selected another evidence task")
	}
	if count(history(t, ctx, c, parent), enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED) != 0 {
		t.Fatal("the restarted raw daemon took an installed workflow task")
	}
	installedPoller := daemon(bins.Daemon, winner)
	var submitted reply
	select {
	case submitted = <-pending:
	case <-ctx.Done():
		t.Fatal("installed daemon did not complete the waiting submission")
	}
	if submitted.err != nil {
		t.Fatalf("installed submit failed: %s", submitted.data)
	}
	accepted := finished(bins.Factory, winner)
	if accepted.Run != decode[contracts.Admission](t, submitted.data).Run || accepted.Run == legacyResult.Run {
		t.Fatal("the waiting submission did not become exactly one independent child")
	}
	replay := func() {
		t.Helper()
		if got := decode[contracts.EnrollmentReceipt](t, command(t, work, bins.Factory, args("enroll", winner)...)); got != receipt {
			t.Fatal("idempotent enrollment changed its receipt")
		}
		if got := admit(bins.Factory, "submit", winner); got.Run != accepted.Run || got.Artifact == nil || *got.Artifact != *accepted.Artifact {
			t.Fatal("idempotent submission changed its child or evidence")
		}
		if count(history(t, ctx, c, parent), enumspb.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_STARTED) != 1 {
			t.Fatal("replay started a duplicate child")
		}
	}
	replay()
	reject(t, work, contracts.CodeConflict, raw, args("status", winner)...)
	installedPoller.stop(t, syscall.SIGTERM)
	rawPoller.stop(t, syscall.SIGTERM)
	c.Close()
	server.stop(t, syscall.SIGTERM)
	startServer()
	c = dial(t, ctx, address)
	daemon(bins.Daemon, winner)
	replay()

	command(t, work, bins.Factory, args("enroll", disjoint)...)
	daemon(bins.Daemon, disjoint)
	admit(bins.Factory, "submit", disjoint)
	if peer := finished(bins.Factory, disjoint); peer.Run == accepted.Run || peer.Scope == accepted.Scope {
		t.Fatal("an independently owned clone at the same commit reused the original run")
	}
}
