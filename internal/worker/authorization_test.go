package worker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func managedRequest(t *testing.T) (contracts.LaunchRequest, contracts.LaunchAuthorization) {
	t.Helper()
	request := fixture()
	request.Kind = contracts.KindCodexSmoke
	request.ProfileSHA256 = contracts.SHA256([]byte("synthetic-profile"))
	request.PolicySHA256 = contracts.SHA256([]byte("reviewed-policy"))
	request.Prepared = &contracts.PreparedProfile{
		ManifestSHA256:  contracts.SHA256([]byte("prepared-manifest")),
		SubjectRevision: "reviewed-revision",
		ConfigSHA256:    contracts.SHA256([]byte("native-config")),
	}
	invocation, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	return request, contracts.LaunchAuthorization{
		SchemaVersion: contracts.Version, Allowed: true, RequestSHA256: invocation.RequestDigest,
		PolicySHA256: request.PolicySHA256, GrantSHA256: contracts.SHA256([]byte("independent-grant")),
		FactsSHA256: contracts.SHA256([]byte("trusted-facts")), DecisionSHA256: contracts.SHA256([]byte("allow-decision")),
	}
}

func authorizeWith(a *contracts.LaunchAuthorization) func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
	return func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) { return a, nil }
}

func TestStoredVerificationReceiptMatchesHistoricalPolicyOnly(t *testing.T) {
	request, approval := managedRequest(t)
	builder := request.Ref
	request.Ref.StepID = "verifier"
	request.Kind, request.ProfileSHA256, request.Prepared, request.FixtureSeconds = contracts.KindFixture, "", nil, 0
	digest := contracts.SHA256([]byte("reviewed candidate"))
	request.Verification = &contracts.CandidateCheck{Builder: builder, EnrollmentSHA256: digest,
		BaseRevision: "base", CandidateRevision: "candidate", TreeObjectID: "tree",
		SourceSHA256: digest, CheckSHA256: digest}
	in, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	approval.RequestSHA256 = in.RequestDigest
	worker := Service{Root: privateRoot(t), Runner: testRunner{start: running}, Authorize: authorizeWith(&approval)}
	recorded := mustStart(t, worker, request)
	lookup := Service{Root: worker.Root}
	request.PolicySHA256 = contracts.SHA256([]byte("upgraded policy"))
	if _, err := lookup.StoredReceipt(t.Context(), request); err == nil {
		t.Fatal("ordinary lookup accepted a different policy")
	}
	actual, err := lookup.StoredVerificationReceipt(t.Context(), request)
	if err != nil || actual.RequestDigest != recorded.RequestDigest || actual.Authorization == nil ||
		actual.Authorization.PolicySHA256 != approval.PolicySHA256 {
		t.Fatalf("historical verifier policy failed evidence lookup: %+v %v", actual, err)
	}
	request.Verification.SourceSHA256 = contracts.SHA256([]byte("different source"))
	_, err = lookup.StoredVerificationReceipt(t.Context(), request)
	assertWorkerCode(t, err, contracts.CodeConflict)
}

func TestUnauthorizedFreshRequestLeavesNoReservation(t *testing.T) {
	for name, configure := range map[string]func(*Service, *contracts.LaunchRequest, *contracts.LaunchAuthorization){
		"missing authorizer": func(s *Service, _ *contracts.LaunchRequest, _ *contracts.LaunchAuthorization) {
			s.Authorize = nil
		},
		"missing policy selector": func(_ *Service, r *contracts.LaunchRequest, _ *contracts.LaunchAuthorization) {
			r.PolicySHA256 = ""
		},
		"policy on an unprepared native request": func(_ *Service, r *contracts.LaunchRequest, _ *contracts.LaunchAuthorization) {
			r.Prepared = nil
		},
		"policy on a deterministic request": func(_ *Service, r *contracts.LaunchRequest, _ *contracts.LaunchAuthorization) {
			r.Kind, r.ProfileSHA256, r.Prepared = contracts.KindFixture, "", nil
		},
		"no allow decision": func(s *Service, _ *contracts.LaunchRequest, _ *contracts.LaunchAuthorization) {
			s.Authorize = authorizeWith(nil)
		},
		"authorization denied": func(_ *Service, _ *contracts.LaunchRequest, a *contracts.LaunchAuthorization) {
			a.Allowed = false
		},
		"authorizer rejected request": func(s *Service, _ *contracts.LaunchRequest, _ *contracts.LaunchAuthorization) {
			s.Authorize = func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
				return nil, contracts.Reject(contracts.CodeInvalid, "policy denied")
			}
		},
		"wrong request digest": func(_ *Service, _ *contracts.LaunchRequest, a *contracts.LaunchAuthorization) {
			a.RequestSHA256 = contracts.SHA256([]byte("different launch"))
		},
		"wrong policy digest": func(_ *Service, _ *contracts.LaunchRequest, a *contracts.LaunchAuthorization) {
			a.PolicySHA256 = contracts.SHA256([]byte("different rule"))
		},
		"malformed decision evidence": func(_ *Service, _ *contracts.LaunchRequest, a *contracts.LaunchAuthorization) {
			a.DecisionSHA256 = "not-a-digest"
		},
	} {
		t.Run(name, func(t *testing.T) {
			request, allow := managedRequest(t)
			service := Service{Root: privateRoot(t), Runner: testRunner{}, Authorize: authorizeWith(&allow)}
			configure(&service, &request, &allow)
			_, err := service.Start(t.Context(), request)
			assertWorkerCode(t, err, contracts.CodeInvalid)
			assertEmptyRoot(t, service.Root)
		})
	}
}

func TestCancellationDuringAuthorizationLeavesNoReservation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	request, allow := managedRequest(t)
	service := Service{Root: privateRoot(t), Runner: testRunner{},
		Authorize: func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
			cancel()
			return &allow, nil
		},
	}
	_, err := service.Start(ctx, request)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled authorization, got %v", err)
	}
	assertEmptyRoot(t, service.Root)
}

func assertEmptyRoot(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("denied launch changed the reservation root: %v %v", entries, err)
	}
}

func TestAuthorizedStartPersistsDecisionAndReconcilesWithoutAuthorizer(t *testing.T) {
	root := privateRoot(t)
	request, allow := managedRequest(t)
	prepared := false
	expected := allow
	service := Service{Root: root,
		Prepare: func(context.Context, contracts.LaunchRequest) error {
			prepared = true
			return nil
		},
		Authorize: func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
			if !prepared {
				t.Fatal("authorization ran before preparation")
			}
			assertEmptyRoot(t, root)
			return &allow, nil
		},
		Runner: testRunner{start: func(_ context.Context, invocation contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			var intent contracts.LaunchInvocation
			var pending contracts.LaunchReceipt
			if err := jsoninput.Load(stepFile(t, root, request.Ref, intentFile), &intent); err != nil {
				t.Fatal(err)
			}
			if err := jsoninput.Load(stepFile(t, root, request.Ref, receiptFile), &pending); err != nil {
				t.Fatal(err)
			}
			if pending.State != contracts.LaunchPending || !pending.LeaseOccupied ||
				intent.Authorization == nil || pending.Authorization == nil || invocation.Authorization == nil ||
				*intent.Authorization != expected || *pending.Authorization != expected || *invocation.Authorization != expected {
				t.Fatal("managed start reached the runner without exact durable authorization")
			}
			allow.DecisionSHA256 = "changed copy"
			return contracts.RunnerObservation{}, errors.New("runner reply lost")
		}},
	}
	lost := mustStart(t, service, request)
	if lost.State != contracts.LaunchUnknown || !lost.LeaseOccupied || lost.Authorization == nil || *lost.Authorization != expected {
		t.Fatalf("lost reply did not retain authorization and occupied lease: %+v", lost)
	}

	restarted := Service{Root: root, Runner: testRunner{observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if in.Authorization == nil || *in.Authorization != expected || in.RequestDigest != expected.RequestSHA256 {
			t.Fatal("retry observed a different authorization or request")
		}
		result := observed(in, contracts.LaunchExited)
		exitCode := 0
		result.ExitCode, result.StopProof = &exitCode, stopProof()
		result.Native = &contracts.NativeObservation{
			ProfileSHA256: request.ProfileSHA256, CompanionUnit: in.CompanionUnit(),
			CompanionInvocationID: "original-companion", CompanionAbsent: true,
			Prepared: request.Prepared, FilesVerified: true,
		}
		return result, nil
	}}}
	finished := mustStart(t, restarted, request)
	if finished.LeaseOccupied || finished.State != contracts.LaunchExited ||
		finished.Authorization == nil || *finished.Authorization != expected {
		t.Fatalf("terminal receipt lost exact authorization: %+v", finished)
	}
	replayed := mustStart(t, Service{Root: root, Runner: testRunner{}}, request)
	if replayed.LeaseOccupied || replayed.Authorization == nil || *replayed.Authorization != expected {
		t.Fatalf("replay lost managed authorization: %+v", replayed)
	}
	changed := request
	changed.PolicySHA256 = contracts.SHA256([]byte("different policy"))
	_, err := restarted.Start(t.Context(), changed)
	assertWorkerCode(t, err, contracts.CodeConflict)
}

func TestCorruptPersistedAuthorizationBlocksReconciliation(t *testing.T) {
	for name, corrupt := range map[string]func(*contracts.LaunchInvocation, *contracts.LaunchReceipt){
		"missing receipt decision": func(_ *contracts.LaunchInvocation, r *contracts.LaunchReceipt) {
			r.Authorization = nil
		},
		"changed receipt facts": func(_ *contracts.LaunchInvocation, r *contracts.LaunchReceipt) {
			r.Authorization.FactsSHA256 = contracts.SHA256([]byte("unrelated facts"))
		},
		"missing evidence in both records": func(i *contracts.LaunchInvocation, r *contracts.LaunchReceipt) {
			i.Authorization, r.Authorization = nil, nil
		},
		"wrong request on both copies": func(i *contracts.LaunchInvocation, r *contracts.LaunchReceipt) {
			wrong := contracts.SHA256([]byte("different request"))
			i.Authorization.RequestSHA256, r.Authorization.RequestSHA256 = wrong, wrong
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := privateRoot(t)
			request, allow := managedRequest(t)
			service := Service{Root: root, Authorize: authorizeWith(&allow),
				Runner: testRunner{start: func(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
					return contracts.RunnerObservation{}, errors.New("lost reply")
				}},
			}
			receipt := mustStart(t, service, request)
			intentPath := stepFile(t, root, request.Ref, intentFile)
			var intent contracts.LaunchInvocation
			if err := jsoninput.Load(intentPath, &intent); err != nil {
				t.Fatal(err)
			}
			corrupt(&intent, &receipt)
			for path, record := range map[string]any{intentPath: intent, stepFile(t, root, request.Ref, receiptFile): receipt} {
				raw, err := json.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			restarted := Service{Root: root, Runner: testRunner{}}
			_, err := restarted.Start(t.Context(), request)
			assertWorkerCode(t, err, contracts.CodeUnknown)
			_, err = restarted.Observe(t.Context(), request.Ref)
			assertWorkerCode(t, err, contracts.CodeUnknown)
			_, err = restarted.Stop(t.Context(), request.Ref)
			assertWorkerCode(t, err, contracts.CodeUnknown)
		})
	}
}
