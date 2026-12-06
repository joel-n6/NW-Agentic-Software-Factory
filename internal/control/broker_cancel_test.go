package control

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

func TestBrokerCancellationPermanentlyFencesTheExactUndispatchedLaunch(t *testing.T) {
	for _, mode := range []string{"before funding", "existing grant", "lost broker response", "broker unavailable"} {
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
			approved, fenced, calls := mode == "existing grant", false, 0
			fund := func() bool {
				if fenced {
					return false
				}
				approved = true
				return true
			}
			close := func(ctx context.Context, got contracts.LaunchRef) error {
				calls++
				local, err := service.StoredNoDispatch(ctx, want)
				if err != nil || local != want || got != ref {
					t.Fatalf("conditional broker closure preceded the durable worker fence: %+v %v", local, err)
				}
				if mode == "broker unavailable" && calls == 1 {
					return errors.New("synthetic broker unavailable")
				}
				// The independent broker closes the exact identity even
				// when approval has not yet reached the broker.
				approved, fenced = false, true
				if mode == "lost broker response" && calls == 1 {
					return errors.New("synthetic lost control reply")
				}
				return nil
			}

			foreign := want
			foreign.JournalID = contracts.SHA256([]byte("a different worker journal"))
			if proof, err := fenceNativeBuild(t.Context(), service, foreign, close); err == nil || proof != nil || calls != 0 {
				t.Fatalf("preapproval fence attempted without the exact local proof: %+v %v", proof, err)
			}
			proof, err := fenceNativeBuild(t.Context(), service, want, close)
			if mode == "lost broker response" || mode == "broker unavailable" {
				var reject *contracts.Error
				if proof != nil || !errors.As(err, &reject) || reject.Code != contracts.CodeUnknown {
					t.Fatalf("unconfirmed broker response reported successful cancellation: %+v %v", proof, err)
				}
				// Reopen the journal and resume from the durable local
				// proof with no worker running and no prepared plan.
				service = worker.Service{Root: root}
				proof, err = fenceNativeBuild(t.Context(), service, want, close)
			}
			if err != nil || proof == nil || *proof != want || approved || !fenced {
				t.Fatalf("could not reconcile exact no-dispatch closure: %+v %v", proof, err)
			}
			if fund() {
				t.Fatal("a later approval revived the closed launch")
			}
		})
	}
}
