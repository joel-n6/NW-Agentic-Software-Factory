package control

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

func TestBrokerCancellationFencesBeforeConfirmingAbsentOrRevokedGrant(t *testing.T) {
	for _, mode := range []string{"before funding", "existing grant", "lost broker response"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Chmod(root, 0o700); err != nil {
				t.Fatal(err)
			}
			journalID, err := worker.JournalID(root)
			if err != nil {
				t.Fatal(err)
			}
			service := worker.Service{Root: root}
			ref := contracts.LaunchRef{
				Scope:  contracts.Scope{ProjectID: "test", RepositoryID: "repo", SourceID: "fixture"},
				Run:    contracts.RunRef{WorkflowID: "work", RunID: "run"},
				StepID: "builder", AttemptID: "one", LaunchID: "fixture",
			}
			want := worker.NoDispatch{Ref: ref, CallSHA256: contracts.SHA256([]byte("exact delivery call")), JournalID: journalID}
			approved, revoked, calls := mode == "existing grant", false, 0
			close := func(ctx context.Context, got contracts.LaunchRef) error {
				calls++
				local, err := service.StoredNoDispatch(ctx, want)
				if err != nil || local != want || got != ref {
					t.Fatalf("conditional broker closure preceded the durable worker fence: %+v %v", local, err)
				}
				if mode == "lost broker response" && calls == 1 {
					return errors.New("synthetic lost control reply")
				}
				// The broker acknowledges either an absent approval or a
				// matching approval whose independent revocation is durable.
				revoked = approved
				return nil
			}
			proof, err := fenceNativeBuild(t.Context(), service, want, close)
			if mode == "lost broker response" {
				var reject *contracts.Error
				if proof != nil || !errors.As(err, &reject) || reject.Code != contracts.CodeUnknown {
					t.Fatalf("lost broker response reported successful cancellation: %+v %v", proof, err)
				}
				proof, err = fenceNativeBuild(t.Context(), service, want, close)
			}
			if err != nil || proof == nil || *proof != want || revoked != approved {
				t.Fatalf("could not reconcile exact no-dispatch closure: %+v %v", proof, err)
			}
		})
	}
}
