package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestCreateBranchDispatchAndReadback(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, dispatch, state, reason, outcome, errorCode    string
		visible, moved, limited, expired, cancel, revokeLost bool
		limitedNoHint                                        bool
		scopeLimited, readbackLimited                        bool
		callerWindow, targetWindow, tokenWindow              time.Duration
		mints, reservations, pushes, revocations             int32
	}{
		{name: "acknowledged and independently observed", dispatch: "attempted", state: "branch_observed",
			reason: "exact_candidate_branch_observed", outcome: "new_ref_acknowledged", visible: true, mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "overall dispatch keeps the shorter caller deadline", dispatch: "attempted", state: "branch_observed",
			reason: "exact_candidate_branch_observed", outcome: "new_ref_acknowledged", visible: true, callerWindow: 8 * time.Second,
			mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "overall dispatch keeps the shorter target deadline", dispatch: "attempted", state: "branch_observed",
			reason: "exact_candidate_branch_observed", outcome: "new_ref_acknowledged", visible: true, targetWindow: 8 * time.Second,
			mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "overall dispatch keeps the shorter token deadline", dispatch: "attempted", state: "branch_observed",
			reason: "exact_candidate_branch_observed", outcome: "new_ref_acknowledged", visible: true, tokenWindow: 8 * time.Second,
			mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "lost transport response with matching public ref", dispatch: "attempted", state: "unconfirmed",
			reason: "git_push_outcome_unconfirmed", outcome: "unconfirmed", visible: true, mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "already current is not an acknowledged creation", dispatch: "attempted", state: "unconfirmed",
			reason: "git_reported_ref_already_current", outcome: "already_current", visible: true, mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "local git did not start", dispatch: "reserved", state: "unconfirmed",
			reason: "git_push_start_unconfirmed", outcome: "not_attempted", mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "candidate changed after mint", dispatch: "not_attempted", state: "blocked",
			moved: true, errorCode: contracts.CodeConflict, mints: 1, revocations: 1},
		{name: "public recheck rate limited after mint", dispatch: "not_attempted", state: "blocked",
			reason: "public_recheck_rate_limited", limited: true, errorCode: contracts.CodeUnknown, mints: 1, revocations: 1},
		{name: "rate-limited recheck and lost token revocation", dispatch: "not_attempted", state: "unconfirmed",
			reason: "token_revocation_unconfirmed", limited: true, revokeLost: true,
			errorCode: contracts.CodeUnknown, mints: 1, revocations: 1},
		{name: "secondary rate-limited recheck without headers and lost revocation", dispatch: "not_attempted", state: "unconfirmed",
			reason: "token_revocation_unconfirmed", limited: true, limitedNoHint: true, revokeLost: true,
			errorCode: contracts.CodeUnknown, mints: 1, revocations: 1},
		{name: "App bot read rate limited before mint", dispatch: "not_attempted", state: "unconfirmed",
			reason: "app_bot_identity_access_or_rate_limit", scopeLimited: true},
		{name: "public readback rate limited after push", dispatch: "attempted", state: "unconfirmed",
			reason: "branch_effect_unconfirmed", outcome: "new_ref_acknowledged", readbackLimited: true,
			mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "deadline followed the reservation", dispatch: "reserved", state: "unconfirmed",
			reason: "dispatch_window_ended_after_reservation", expired: true, mints: 1, reservations: 1, revocations: 1},
		{name: "cancellation during push", dispatch: "attempted", state: "unconfirmed",
			reason: "branch_dispatch_interrupted", outcome: "new_ref_acknowledged", cancel: true, visible: true, mints: 1, reservations: 1, pushes: 1, revocations: 1},
		{name: "lost revocation response", dispatch: "attempted", state: "unconfirmed",
			reason: "token_revocation_unconfirmed", outcome: "new_ref_acknowledged", revokeLost: true, visible: true, mints: 1, reservations: 1, pushes: 1, revocations: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enrollment, intent := stagedTestIntent(t)
			if tc.targetWindow > 0 {
				intent.Target.Deadline = observedTime.Add(tc.targetWindow)
			}
			target := intent.Target
			app := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 77441, InstallationID: 39552, AccountID: 142}
			credential := testApplicationJWT(t, key, app.AppID)
			fixture := newAppFixture(target, app, "contents")
			if tc.tokenWindow > 0 {
				fixture.mint["expires_at"] = observedTime.Add(tc.tokenWindow)
			}
			replies := branchPushTestReplies()
			replies[testRepo] = stagedReplace(`"type":"User"`, `"type":"Organization"`)(replies[testRepo])
			mintPath := fmt.Sprintf("/app/installations/%d/access_tokens", app.InstallationID)
			var mints, reservations, pushes, revocations atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.TLS == nil || r.Header.Get("X-GitHub-Api-Version") != apiVersion || r.Header.Get("Cookie") != "" {
					t.Error("unexpected API transport")
				}
				auth := ""
				status := http.StatusOK
				var value any
				switch {
				case r.Method == http.MethodGet && r.URL.Path == testRepo+"/installation":
					auth, value = credential, fixture.installation
				case r.Method == http.MethodGet && r.URL.Path == "/app":
					auth, value = credential, map[string]any{"id": app.AppID, "slug": "factory-trial"}
				case r.Method == http.MethodGet && r.URL.Path == "/users/factory-trial[bot]":
					if tc.scopeLimited {
						w.Header().Set("Retry-After", "120")
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					value = appAccount{ID: intent.AppBotID, Type: "Bot", Login: "factory-trial[bot]"}
				case r.Method == http.MethodPost && r.URL.Path == mintPath:
					auth, status, value = credential, http.StatusCreated, fixture.mint
					mints.Add(1)
					var actual struct {
						RepositoryIDs []uint64          `json:"repository_ids"`
						Permissions   map[string]string `json:"permissions"`
					}
					if err := json.NewDecoder(r.Body).Decode(&actual); err != nil ||
						len(actual.RepositoryIDs) != 1 || actual.RepositoryIDs[0] != target.RepositoryID ||
						len(actual.Permissions) != 1 || actual.Permissions["contents"] != "write" {
						t.Error("mint did not request one repository and Contents write")
					}
				case r.Method == http.MethodGet && r.URL.Path == "/installation/repositories":
					auth, value = testAppToken, fixture.inventory
				case r.Method == http.MethodDelete && r.URL.Path == "/installation/token":
					auth, status = testAppToken, http.StatusNoContent
					revocations.Add(1)
					if tc.revokeLost {
						status = http.StatusServiceUnavailable
					}
				default:
					reply, ok := replies[r.URL.RequestURI()]
					if r.Method != http.MethodGet || !ok {
						t.Errorf("unexpected API request %s %s", r.Method, r.URL.RequestURI())
						w.WriteHeader(http.StatusNotFound)
						return
					}
					switch r.URL.Path {
					case testRepo:
						if tc.readbackLimited && revocations.Load() > 0 {
							w.Header().Set("Retry-After", "120")
							w.WriteHeader(http.StatusTooManyRequests)
							return
						}
					case fixtureNamespaceInventory:
						if tc.limited && mints.Load() > 0 {
							if tc.limitedNoHint {
								w.WriteHeader(http.StatusForbidden)
								_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`))
							} else {
								w.Header().Set("Retry-After", "120")
								w.WriteHeader(http.StatusTooManyRequests)
							}
							return
						}
						if tc.moved && mints.Load() > 0 {
							reply = branchInventory(target.HeadBranch)(reply)
						}
					case fixtureExactHead:
						if revocations.Load() != 1 {
							t.Error("public observation preceded token cleanup")
						}
						if !tc.visible {
							reply = testReply{code: http.StatusNotFound}
						}
					}
					status, value = reply.code, json.RawMessage(reply.body)
					if status == 0 {
						status = http.StatusOK
					}
				}
				if auth != "" {
					auth = "Bearer " + auth
				}
				if r.Header.Get("Authorization") != auth {
					t.Errorf("unexpected credential on %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(status)
				if value != nil && (status == http.StatusOK || status == http.StatusCreated) {
					if err := json.NewEncoder(w).Encode(value); err != nil {
						t.Errorf("encode fixture response: %v", err)
					}
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var callerDeadline time.Time
			if tc.callerWindow > 0 {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, tc.callerWindow)
				defer stop()
				callerDeadline, _ = ctx.Deadline()
			}
			current := observedTime
			now := func() time.Time { return current }
			dispatchStart := time.Now()
			reserve := func(ctx context.Context) error {
				reservations.Add(1)
				deadline, ok := ctx.Deadline()
				switch {
				case !ok:
					t.Error("dispatch context has no deadline")
				case tc.callerWindow > 0 && deadline.After(callerDeadline):
					t.Error("dispatch extended past the caller's deadline")
				case tc.targetWindow > 0 && deadline.After(dispatchStart.Add(tc.targetWindow+time.Second)):
					t.Error("dispatch extended past the target's deadline")
				case tc.tokenWindow > 0 && time.Until(deadline) > tc.tokenWindow:
					t.Error("dispatch extended past the token deadline")
				case tc.callerWindow == 0 && tc.targetWindow == 0 && tc.tokenWindow == 0 && time.Until(deadline) <= timeout:
					t.Error("branch reservation shared the shorter anonymous preflight budget")
				}
				if tc.expired {
					current = target.Deadline
				}
				return nil
			}
			objectDirectory := t.TempDir()
			push := func(ctx context.Context, objectDirectoryArg string, selected Target, format, token string) GitPushObservation {
				pushes.Add(1)
				if reservations.Load() != 1 || revocations.Load() != 0 || mints.Load() != 1 ||
					ctx.Err() != nil || objectDirectoryArg != objectDirectory || selected != target || format != "sha1" || token != testAppToken {
					t.Error("Git transport did not receive exact approved, reserved inputs before cleanup")
				}
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > timeout ||
					tc.callerWindow > 0 && deadline.After(callerDeadline) {
					t.Error("Git transport escaped its own or its caller's deadline")
				}
				if tc.cancel {
					cancel()
				}
				reason := tc.reason
				if tc.outcome == "new_ref_acknowledged" {
					reason = "git_reported_new_ref"
				}
				return GitPushObservation{State: tc.outcome, Reason: reason, ProcessStarted: tc.outcome != "not_attempted"}
			}
			got, err := createBranch(ctx, enrollment, intent, app, objectDirectory, "sha1", strings.NewReader(credential), reserve,
				server.Client(), server.URL, now, push)
			if tc.errorCode == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.errorCode != "" {
				var typed *contracts.Error
				if !errors.As(err, &typed) || typed.Code != tc.errorCode {
					t.Fatalf("got %v, want %s", err, tc.errorCode)
				}
				if tc.limited && !tc.limitedNoHint && !strings.Contains(typed.Message, "branch-reconcile at or after "+observedTime.Add(2*time.Minute).Format(time.RFC3339)) {
					t.Fatalf("rate-limited recheck returned no retry time: %v", err)
				}
				if tc.limitedNoHint && !strings.Contains(typed.Message, "wait at least one minute, then use read-only branch-reconcile") {
					t.Fatalf("headerless secondary limit returned no fallback wait: %v", err)
				}
			}
			if got.DispatchStatus != tc.dispatch || got.State != tc.state || got.Reason != tc.reason ||
				mints.Load() != tc.mints || reservations.Load() != tc.reservations || pushes.Load() != tc.pushes ||
				revocations.Load() != tc.revocations {
				t.Fatalf("unexpected outcome %+v (mint=%d reserve=%d push=%d revoke=%d)",
					got, mints.Load(), reservations.Load(), pushes.Load(), revocations.Load())
			}
			wire, marshalErr := json.Marshal(got)
			var saved BranchCreation
			if marshalErr != nil || json.Unmarshal(wire, &saved) != nil {
				t.Fatal("branch receipt round trip failed")
			}
			status, readErr := saved.PushTokenStatus(target, app, observedTime.Add(-time.Minute), observedTime)
			switch {
			case tc.state == "branch_observed":
				if readErr != nil || status != "revoked" {
					t.Fatalf("expected recorded revocation, got %q %v", status, readErr)
				}
			case tc.revokeLost && tc.pushes == 1:
				if readErr != nil || status != "unconfirmed" {
					t.Fatalf("expected cleanup hold, got %q %v", status, readErr)
				}
				after, expiryErr := saved.PushTokenStatus(target, app, observedTime.Add(-time.Minute), *saved.AppScope.ExpiresAt)
				if expiryErr != nil || after != "expired" {
					t.Fatal("missing token expiry readback")
				}
			default:
				if readErr == nil {
					t.Fatalf("incomplete push yielded status %q", status)
				}
			}
			if tc.reservations != 0 {
				wantObservation := "branch_not_observed"
				if tc.visible {
					wantObservation = "branch_observed"
				}
				if tc.readbackLimited {
					wantObservation = "unconfirmed"
				}
				if got.Observation == nil || got.Observation.State != wantObservation {
					t.Fatalf("independent ref observation got %+v; want %s", got.Observation, wantObservation)
				}
			}
			retry := observedTime.Add(2 * time.Minute)
			if tc.limited && !tc.limitedNoHint && tc.revokeLost && !got.RetryAt.Equal(retry) {
				t.Fatalf("lost token revocation erased recheck retry time: %+v", got)
			}
			if tc.limitedNoHint && !got.RetryAt.IsZero() {
				t.Fatalf("headerless secondary limit invented a retry time: %+v", got)
			}
			if tc.scopeLimited && (got.AppScope == nil || !got.AppScope.RetryAt.Equal(retry)) {
				t.Fatalf("App-scope receipt lost the retry time: %+v", got.AppScope)
			}
			if tc.readbackLimited && (got.Observation == nil || !got.Observation.RetryAt.Equal(retry)) {
				t.Fatalf("branch readback lost the retry time: %+v", got.Observation)
			}
			encoded, err := json.Marshal(got)
			if err != nil || strings.Contains(string(encoded), testAppToken) || strings.Contains(string(encoded), credential) {
				t.Fatal("creation receipt contained credentials or could not be encoded")
			}
		})
	}
}
