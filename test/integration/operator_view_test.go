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
)

func TestOperatorWorkView(t *testing.T) {
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	work := t.TempDir()
	factory := filepath.Join(work, "factory")
	daemon := filepath.Join(work, "factoryd")
	for _, binary := range []string{factory, daemon} {
		command(t, repo, "go", "build", "-o", binary, "./cmd/"+filepath.Base(binary))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	port := freePort(t)
	address := net.JoinHostPort("127.0.0.1", port)
	start(t, ctx, repo, filepath.Join(repo, "scripts", "start-temporal.sh"), filepath.Join(work, "temporal"), port)
	dial(t, ctx, address)
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	targets := decode[fixture.Pair](t, command(t, work, factory, "fixture", "--dir", filepath.Join(work, "sources"),
		"--object-format", "sha256", "--project-mode", "separate", "--port", port))
	a, b := targets.Repositories[0], targets.Repositories[1]
	dir, err := os.MkdirTemp("/tmp", "factory-view-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockets := []string{filepath.Join(dir, "a.sock"), filepath.Join(dir, "b.sock")}
	online := func(socket string) {
		t.Helper()
		until(t, ctx, 10*time.Second, "owner socket to appear", func() bool {
			info, err := os.Lstat(socket)
			return err == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm() == 0o600
		})
	}
	submit := func(target fixture.Target) contracts.Admission {
		t.Helper()
		return decode[contracts.Admission](t, command(t, work, factory, "submit", "--enrollment", target.Enrollment,
			"--receipt", target.Receipt, "--manifest", target.Manifest))
	}
	list := func(socket string, flags ...string) contracts.OperatorWorkPage {
		t.Helper()
		return decode[contracts.OperatorWorkPage](t, command(t, work, factory, append([]string{"operator", "list", "--socket", socket}, flags...)...))
	}
	pollers := make([]*process, 2)
	for i, target := range targets.Repositories {
		command(t, work, factory, "enroll", "--enrollment", target.Enrollment, "--receipt", target.Receipt)
		pollers[i] = start(t, ctx, work, daemon, "--enrollment", target.Enrollment,
			"--operator-socket", sockets[i], "--operator-receipt", target.Receipt)
		online(sockets[i])
		if page := list(sockets[i]); len(page.Items) != 0 {
			t.Fatalf("new enrollment returned existing work: %+v", page)
		}
	}
	foreignSocket := filepath.Join(dir, "foreign.sock")
	if _, err := invoke(ctx, work, daemon, "--enrollment", b.Enrollment,
		"--operator-socket", foreignSocket, "--operator-receipt", a.Receipt); err == nil {
		t.Fatal("daemon accepted a foreign enrollment receipt")
	}
	if _, err := os.Lstat(foreignSocket); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("daemon exposed a socket under a foreign receipt")
	}
	first := submit(a)
	active := list(sockets[0])
	if len(active.Items) != 1 || active.Items[0].Run != first.Run || active.Items[0].State != "running" {
		t.Fatalf("expected one exact running admission: %+v", active)
	}
	if empty := list(sockets[1]); len(empty.Items) != 0 || empty.Scope == active.Scope {
		t.Fatalf("peer with no admitted work exposed foreign work: %+v", empty)
	}
	second := submit(b)
	if first.TaskID != second.TaskID || first.SubmissionID != second.SubmissionID || first.Run == second.Run {
		t.Fatal("the fixture did not exercise colliding local identities")
	}
	reject(t, work, contracts.CodeInvalid, factory, "operator", "list", "--socket", sockets[0], "--manifest", b.Manifest)
	reject(t, work, contracts.CodeConflict, factory, "operator", "status", "--socket", sockets[0], "--manifest", a.Manifest,
		"--run-id", second.Run.RunID)
	reject(t, work, contracts.CodeConflict, factory, "operator", "status", "--socket", sockets[1], "--manifest", b.Manifest,
		"--run-id", first.Run.RunID)
	for i, admitted := range []contracts.Admission{first, second} {
		until(t, ctx, 20*time.Second, "one matching terminal work item", func() bool {
			page := list(sockets[i])
			if len(page.Items) != 1 || page.Scope != admitted.Scope || page.EpochID != admitted.EpochID || page.Items[0].Run != admitted.Run {
				t.Fatalf("socket returned foreign or missing admission: %+v", page)
			}
			item := page.Items[0]
			return item.State == "succeeded" && contracts.IsDigest(item.ArtifactSHA256) &&
				item.RequestSHA256 == admitted.RequestDigest && len(item.PermittedNextActions) == 0
		})
		if trailing := list(sockets[i], "--after", admitted.SubmissionID); len(trailing.Items) != 0 {
			t.Fatalf("cursor repeated a known row: %+v", trailing)
		}
	}
	pollers[0].stop(t, syscall.SIGTERM)
	pollers[0] = start(t, ctx, work, daemon, "--enrollment", a.Enrollment,
		"--operator-socket", sockets[0], "--operator-receipt", a.Receipt)
	online(sockets[0])
	restored := list(sockets[0])
	if len(restored.Items) != 1 || restored.Items[0].Run != first.Run || restored.Items[0].State != "succeeded" {
		t.Fatalf("restart did not replay the same ledger: %+v", restored)
	}
}
