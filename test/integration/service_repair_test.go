//go:build integration

package integration

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
)

// Use the cold restore fixture's real handoff. Every scenario gets a distinct
// private evidence directory and uses only the ephemeral fixture key.
func checkSigningRecovery(t *testing.T, e contracts.Enrollment, m contracts.Manifest, a contracts.Admission, pull contracts.ReviewPullIdentity, fresh contracts.DraftRepair, key ed25519.PrivateKey) {
	t.Helper()
	for _, name := range []string{"concurrent", "lost reply", "invalid signature", "expired during signing", "changed check", "changed correction", "stale handoff", "different PR", "prior owner", "lost evidence", "renewal", "changed failure", "other store"} {
		t.Run("service signing/"+name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "evidence")
			enrolled := e
			enrolled.EvidenceRoot = root
			enrolled.TaskQueue = contracts.ExpectedDeliveryTaskQueue(root, enrolled.Scope, *enrolled.Delivery)
			now := fresh.AuthorizedAt
			var calls atomic.Int32
			current := func() time.Time { return now }
			sign := func(_ context.Context, d contracts.DraftRepair) (string, error) {
				calls.Add(1)
				if d != fresh {
					return "", errors.New("unexpected request")
				}
				payload, err := d.ServiceSigningBytes(enrolled)
				if err != nil {
					return "", err
				}
				signature := base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload))
				switch name {
				case "lost reply":
					return "", errors.New("response unavailable")
				case "invalid signature":
					return "invalid", nil
				case "expired during signing":
					now = d.Deadline
				}
				return signature, nil
			}
			original, request, pr := a, fresh, pull
			wantCalls := int32(1)
			switch name {
			case "other store":
				root += "-other"
				wantCalls = 0
			case "changed check":
				request.Service.Check.AppID++
				wantCalls = 0
			case "changed correction":
				request.Correction += " extra"
				wantCalls = 0
			case "stale handoff":
				original.State = "FAILED"
				wantCalls = 0
			case "different PR":
				pr.PullID++
				wantCalls = 0
			case "prior owner":
				owner := fresh
				owner.Service = contracts.DraftRepairServiceDecision{}
				owner.OwnerUID = 42
				if _, err := (evidence.Store{Root: root}).RecordDraftRepair(t.Context(), a, 42, owner); err != nil {
					t.Fatal(err)
				}
				wantCalls = 0
			}
			run := func() (contracts.DraftRepair, error) {
				return (evidence.Store{Root: root}).RequestServiceDraftRepair(t.Context(), enrolled, m, original, pr, request, current, sign)
			}
			var signed contracts.DraftRepair
			if name == "concurrent" {
				results := make(chan contracts.DraftRepair, 8)
				for range 8 {
					go func() { d, _ := run(); results <- d }()
				}
				for range 8 {
					if d := <-results; d != (contracts.DraftRepair{}) {
						if signed != (contracts.DraftRepair{}) && signed != d {
							t.Fatal("different decisions")
						}
						signed = d
					}
				}
				if signed.Service.Signature == "" {
					t.Fatal("no winner")
				}
			} else {
				var err error
				signed, err = run()
				success := name == "lost evidence" || name == "renewal" || name == "changed failure"
				if (err == nil) != success {
					t.Fatalf("initial reservation: %v", err)
				}
			}
			if name == "lost evidence" {
				matches, err := filepath.Glob(filepath.Join(root, "*", "draft-repair-*", "evidence.json"))
				if err != nil || len(matches) != 1 {
					t.Fatal("missing fixture decision")
				}
				if err = os.Remove(matches[0]); err != nil {
					t.Fatal(err)
				}
			}
			if name == "renewal" || name == "changed failure" {
				now = now.Add(time.Second)
				var err error
				request, err = contracts.PrepareServiceRepair(enrolled, m, a, pull, fresh.Feedback.PublicationSHA256, fresh.Feedback, fresh.Correction, now)
				if err != nil {
					t.Fatal(err)
				}
				if name == "changed failure" {
					request.Feedback.EvidenceID = "93"
				}
			}
			got, err := run()
			if name == "concurrent" || name == "renewal" {
				if err != nil || got != signed || got.Deadline != fresh.Deadline {
					t.Fatalf("lost original decision: %v", err)
				}
			} else if err == nil || got != (contracts.DraftRepair{}) {
				t.Fatal("unexpected reservation after restart")
			}
			if calls.Load() != wantCalls {
				t.Fatalf("signing calls %d want %d", calls.Load(), wantCalls)
			}
		})
	}
}
