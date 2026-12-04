package github

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// DraftCreation keeps dispatch, public readback, and token cleanup distinct.
// An attempted dispatch consumes the owner's durable intent even when its
// response is lost or GitHub refuses the operation.
type DraftCreation struct {
	SchemaVersion  int                  `json:"schema_version"`
	State          string               `json:"state"`
	Reason         string               `json:"reason"`
	DispatchStatus string               `json:"dispatch_status"`
	AppScope       *AppScopeObservation `json:"app_scope,omitempty"`
	// ResponseDraft contains unverified lookup hints from the creation response.
	ResponseDraft  *DraftIDs            `json:"response_draft,omitempty"`
	Reconciliation *DraftReconciliation `json:"reconciliation,omitempty"`
}

// CreateDraft attempts to create a single draft for an operator-staged branch.
// reserve must durably consume the exact authorization or refuse the attempt.
func CreateDraft(ctx context.Context, e contracts.Enrollment, intent DraftIntent, installation AppInstallationTarget,
	jwt io.Reader, reserve func(context.Context) error) (DraftCreation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return createDraft(ctx, e, intent, installation, jwt, reserve, client, apiOrigin, time.Now)
}

func createDraft(ctx context.Context, e contracts.Enrollment, intent DraftIntent, installation AppInstallationTarget,
	jwt io.Reader, reserve func(context.Context) error, client *http.Client, origin string, now func() time.Time) (DraftCreation, error) {
	out := DraftCreation{SchemaVersion: contracts.Version, State: "blocked", DispatchStatus: "not_attempted"}
	t := intent.Target
	if reserve == nil {
		return out, contracts.Reject(contracts.CodeInvalid, "draft creation requires a durable reservation")
	}
	window, err := stagedDraftWindow(e, intent, now())
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	root := "/repos/" + t.Owner + "/" + t.Repository
	if err := verifyStagedDraft(ctx, e, intent, client, origin, now); err != nil {
		return out, err
	}

	repoURL := "https://github.com/" + t.Owner + "/" + t.Repository
	payload, err := json.Marshal(struct {
		Title               string `json:"title"`
		Head                string `json:"head"`
		Base                string `json:"base"`
		Body                string `json:"body"`
		Draft               bool   `json:"draft"`
		MaintainerCanModify bool   `json:"maintainer_can_modify"`
	}{
		Title: "Factory fixture candidate", Head: t.HeadBranch, Base: t.BaseBranch, Draft: true,
		Body: "**At draft creation, the required PR check is awaiting observation.** " +
			"Open this pull request's **Checks** tab for `" + fixtureDraftCheck + "` and its logs.\n\n" +
			"[Compare the reviewed base and candidate](" + repoURL + "/compare/" + t.BaseSHA + "..." + t.HeadSHA + "). " +
			"Candidate commit `" + t.HeadSHA + "`.\n\n<!-- factory-draft-intent: " + intent.Marker + " -->\n",
	})
	if err != nil {
		return out, err
	}

	var retained DraftIDs
	scope, err := withAppScope(ctx, e, t, installation, "draft", jwt, client, origin, apiVersion, now, intent.AppBotID,
		func(ctx context.Context, api *appScopeHTTP, token string, expiry time.Time) error {
			if err := verifyStagedDraftRefs(ctx, e, intent, client, origin, now); err != nil {
				return err
			}
			windowOpen := func() bool {
				current := now()
				return ctx.Err() == nil && current.Before(t.Deadline) && current.Before(expiry)
			}
			if !windowOpen() {
				return contracts.Reject(contracts.CodeExpired, "draft dispatch window ended before reservation")
			}
			if err := reserve(ctx); err != nil {
				return err
			}
			out.DispatchStatus = "reserved"
			if !windowOpen() {
				return contracts.Reject(contracts.CodeUnknown, "draft reservation was consumed and dispatch could not be confirmed")
			}

			out.DispatchStatus = "attempted"
			var ids pullIdentity
			_, _, reason := api.request(ctx, http.MethodPost, root+"/pulls", token, string(payload), http.StatusCreated, &ids)
			if reason == "" && ids.ID != 0 && ids.Number != 0 {
				retained = DraftIDs{ID: ids.ID, Number: ids.Number}
				out.ResponseDraft = &retained
			}
			return nil
		})
	if scope.SchemaVersion != 0 {
		out.AppScope = &scope
	}
	if out.DispatchStatus == "not_attempted" {
		if scope.RevocationStatus == "unconfirmed" {
			out.State, out.Reason = scope.State, scope.Reason
			return out, nil
		}
		if err == nil {
			out.State, out.Reason = scope.State, scope.Reason
		}
		return out, err
	}

	out.State, out.Reason = "unconfirmed", "draft_effect_unconfirmed"
	// A canceled request can have taken effect. Read back once via the same
	// bounded public observer without sending another write.
	readback, reconcileErr := reconcileDraft(context.WithoutCancel(ctx), e, intent, retained, client, origin, now)
	if reconcileErr != nil {
		return out, reconcileErr
	}
	out.Reconciliation = &readback
	if scope.RevocationStatus != "revoked" {
		out.Reason = "token_revocation_unconfirmed"
		return out, nil
	}
	if err != nil {
		out.Reason = "dispatch_window_ended_after_reservation"
		return out, nil
	}
	if readback.State == "draft_observed" {
		out.State, out.Reason = readback.State, readback.Reason
	}
	return out, nil
}
