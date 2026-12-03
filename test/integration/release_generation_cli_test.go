//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func assertInstalledOperatorPinsRelease(t *testing.T, parent context.Context, work, cli, standalone string, activation []string, manifest string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	socketDir, err := os.MkdirTemp("/tmp", "factory-release-op-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	socket := filepath.Join(socketDir, "owner.sock")
	entered := make(chan struct{})
	finish, release := context.WithCancel(ctx)
	defer release()
	srv, err := operator.Bind(ctx, socket, func(_ context.Context, _ uint32, req operator.Request) (contracts.Admission, error) {
		if req.Operation != operator.Cancel {
			return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "expected the current CLI cancel request")
		}
		close(entered)
		<-finish.Done()
		digest, err := contracts.Digest(req.Manifest)
		return contracts.Admission{SchemaVersion: contracts.Version, Scope: req.Manifest.Scope,
			EpochID: req.Manifest.EpochID, TaskID: req.Manifest.TaskID, SubmissionID: req.Manifest.SubmissionID, RequestDigest: digest,
			Run: contracts.RunRef{WorkflowID: req.Manifest.WorkflowID(), RunID: req.RunID}}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	server := make(chan error, 1)
	go func() { server <- srv.Serve() }()
	type reply struct {
		body []byte
		err  error
	}
	done := make(chan reply, 1)
	go func() {
		body, err := invoke(ctx, work, cli, "operator", "cancel", "--socket", socket, "--manifest", manifest, "--run-id", "fixture-operator-run")
		done <- reply{body, err}
	}()
	select {
	case <-entered:
	case early := <-done:
		t.Fatalf("installed CLI did not reach the owner socket: %s (%v)", early.body, early.err)
	case err := <-server:
		t.Fatalf("owner socket stopped before the CLI request: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// No installed daemon shares this lock. Only the running CLI may fence the
	// standalone activation while the owner operation is in progress.
	body, err := invoke(ctx, work, standalone, activation...)
	if err == nil {
		t.Fatalf("release changed while an installed operator command was running: %s", body)
	}
	failure := decode[contracts.Error](t, body)
	if failure.Code != contracts.CodeConflict || !strings.Contains(failure.Message, "generation is busy") {
		t.Fatalf("in-flight owner operation did not fence activation: %+v", failure)
	}
	release()
	completed := <-done
	if completed.err != nil {
		t.Fatalf("installed CLI did not finish its owner operation: %s (%v)", completed.body, completed.err)
	}
}
