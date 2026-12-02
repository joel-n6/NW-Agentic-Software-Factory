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

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	enumspb "go.temporal.io/api/enums/v1"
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
		command(t, repo, "go", "build", "-o", path, "./cmd/"+filepath.Base(path))
	}
	installation := filepath.Join(work, "installation")
	if err := os.Mkdir(installation, 0o700); err != nil {
		t.Fatal(err)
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
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())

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
