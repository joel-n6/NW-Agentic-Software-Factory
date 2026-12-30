package github

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRepairReadyTransition(t *testing.T) {
	e, pr := inputs(t)
	target := DelegatedTarget{Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
		Pull:   contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA},
		Branch: TrialBase, Strategy: "merge", Directory: "docs/trials", Issue: 15, PublisherBotID: 99, Criteria: contracts.SHA256([]byte("criteria"))}
	target.Profiles.Code.AppID = 42
	pub := TrialPublisher{Target: target, Installation: AppInstallationTarget{AppID: 37}}
	marker := contracts.SHA256([]byte("first handoff"))
	green := DraftCI{Pull: target.Pull, PublicationSHA256: contracts.SHA256([]byte("publication")), ChecksSHA256: contracts.SHA256([]byte("checks"))}
	if _, err := pub.MarkRepairReady(t.Context(), e, green, marker); err == nil {
		t.Fatal("missing independent reader")
	}
	const node = "PR_fixture"
	plan, err := pub.readyPlan(green, marker, node)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Intent.Operation != "ready" || plan.Intent.Head != headSHA || plan.Intent.PullNumber != target.Pull.PullNumber || plan.Intent.RequestSHA256 != contracts.SHA256([]byte(plan.Body)) {
		t.Fatal("reservation not bound to payload")
	}
	for _, name := range []string{"exact", "stale checks", "failed", "other publisher", "wrong marker", "wrong actor", "wrong head", "wrong base", "no node", "already ready", "other node", "still draft", "closed", "missing draft flag", "wrong nonce", "partial result", "response moved", "lost response", "quota"} {
		t.Run(name, func(t *testing.T) {
			ci, writer := green, pub
			switch name {
			case "failed":
				ci.Failure.Kind = contracts.DraftRepairCheckFailure
			case "stale checks":
				ci.ChecksSHA256 = contracts.SHA256([]byte("other"))
			case "other publisher":
				writer.Installation.AppID = 42
			}
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == testRepo+"/pulls/3" {
					body := strings.NewReplacer("fixture/change", pub.branch(), "main", TrialBase).Replace(wirePR())
					raw := strings.Replace(body, "{", fmt.Sprintf(`{"node_id":%q,"title":%q,"body":%q,"user":{"id":99,"type":"Bot"},`, node, repairTitle, repairMarker(marker)), 1)
					if writes.Load() != 0 && name != "still draft" || name == "already ready" {
						raw = strings.Replace(raw, `"draft":true`, `"draft":false`, 1)
					}
					switch name {
					case "wrong marker":
						raw = strings.Replace(raw, marker, "other", 1)
					case "wrong actor":
						raw = strings.Replace(raw, `"id":99`, `"id":98`, 1)
					case "wrong head":
						raw = strings.ReplaceAll(raw, headSHA, baseSHA)
					case "wrong base":
						raw = strings.ReplaceAll(raw, baseSHA, headSHA)
					case "no node":
						raw = strings.Replace(raw, node, "", 1)
					case "other node":
						if writes.Load() != 0 {
							raw = strings.Replace(raw, node, "PR_another", 1)
						}
					case "quota":
						http.Error(w, "quota", 429)
						return
					}
					fmt.Fprint(w, raw)
					return
				}
				if r.Method != "POST" || r.URL.Path != "/graphql" || writes.Add(1) != 1 {
					t.Error("unexpected dispatch")
					http.Error(w, "unexpected", 400)
					return
				}
				data, _ := io.ReadAll(r.Body)
				var request struct {
					Query     string
					Variables struct{ Input map[string]string }
				}
				if json.Unmarshal(data, &request) != nil || request.Query != markReadyMutation || request.Variables.Input["pullRequestId"] != node || request.Variables.Input["clientMutationId"] != plan.Nonce || len(request.Variables.Input) != 2 || string(data) != plan.Body {
					t.Error("unexpected GraphQL request")
				}
				raw := fmt.Sprintf(`{"data":{"markPullRequestReadyForReview":{"clientMutationId":%q,"pullRequest":{"id":%q,"number":3,"isDraft":false,"state":"OPEN","headRefOid":%q,"baseRefOid":%q}}}}`, plan.Nonce, node, headSHA, baseSHA)
				switch name {
				case "lost response":
					return
				case "closed":
					raw = strings.Replace(raw, "OPEN", "CLOSED", 1)
				case "wrong nonce":
					raw = strings.Replace(raw, plan.Nonce, "other", 1)
				case "missing draft flag":
					raw = strings.Replace(raw, `"isDraft":false,`, "", 1)
				case "partial result":
					raw = strings.Replace(raw, "{", `{"errors":[{"message":"partial"}],`, 1)
				case "response moved":
					raw = strings.Replace(raw, headSHA, baseSHA, 1)
				}
				fmt.Fprint(w, raw)
			}))
			defer server.Close()
			p := &probe{client: server.Client(), origin: server.URL}
			before, err := writer.readReadyPlan(t.Context(), p, ci, marker, true)
			switch name {
			case "failed", "other publisher", "wrong marker", "wrong actor", "wrong head", "wrong base", "no node", "already ready", "quota":
				if err == nil || writes.Load() != 0 {
					t.Fatal("accepted invalid draft")
				}
				return
			case "stale checks":
				if err != nil || before.Intent == plan.Intent {
					t.Fatal("same intent after CI changed")
				}
				return
			}
			if err != nil || before != plan {
				t.Fatal("missing plan", err)
			}
			err = before.send(t.Context(), &appScopeHTTP{client: server.Client(), origin: server.URL, version: apiVersion}, "fixture")
			if writes.Load() != 1 {
				t.Fatal("wrong number of writes")
			}
			if name != "exact" && name != "still draft" && name != "other node" {
				if err == nil {
					t.Fatal("ambiguous response accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			after, err := writer.readReadyPlan(t.Context(), p, ci, marker, false)
			if (err == nil && after == before) != (name == "exact") {
				t.Fatal("incorrect postcondition", err)
			}
		})
	}
}

func TestRepairedReviewHistory(t *testing.T) {
	for _, name := range []string{"exact", "automatic", "old request", "duplicate request", "duplicate ready", "wrong actor", "wrong App", "wrong commit", "old event", "force push", "draft again", "late commit", "missing commit", "unexpected parent", "edited", "human", "wrong request App", "lost reply"} {
		t.Run(name, func(t *testing.T) {
			event, summary, _, first, _ := hostedTestEvents(t)
			_, _, _, last, _ := hostedTestEvents(t)
			first.SHA = strings.Repeat("4", len(headSHA))
			last.Parents[0].SHA = first.SHA
			target := DelegatedTarget{PublisherBotID: 99}
			target.Repository.Owner, target.Repository.Name = "fixture", "example"
			target.Pull.Base, target.Pull.Head, target.Pull.PullNumber = baseSHA, headSHA, 3
			pub := TrialPublisher{Target: target, Installation: AppInstallationTarget{AppID: 37}}
			mark := readyEvent{hostedEvent: hostedEvent{ID: 50, Event: "ready_for_review", Created: observedTime}, Actor: appAccount{ID: 99, Type: "Bot"}}
			code := event(41, codeRequest)
			security := event(42, securityRequest)
			for _, ev := range []*hostedEvent{&code, &security} {
				ev.App.ID = 37
				ev.User.ID = 99
			}
			events := []readyEvent{{hostedEvent: first}, {hostedEvent: last}, mark, {hostedEvent: code}, {hostedEvent: security}}
			switch name {
			case "automatic":
				events = append(events[:3], readyEvent{hostedEvent: summary})
			case "lost reply":
				events = events[:4]
			case "old request":
				events[1], events[3] = events[3], events[1]
			case "duplicate request":
				events = append(events, events[4])
			case "duplicate ready":
				events = append(events, mark)
			case "wrong actor":
				events[2].Actor.ID++
			case "wrong App":
				events[2].App.ID = 38
			case "wrong commit":
				events[2].Commit = first.SHA
			case "old event":
				events[2].Created = observedTime.Add(-time.Hour)
			case "force push":
				events = append(events, readyEvent{hostedEvent: hostedEvent{Event: "head_ref_force_pushed"}})
			case "draft again":
				events = append(events, readyEvent{hostedEvent: hostedEvent{Event: "convert_to_draft"}})
			case "late commit":
				events[1], events[2] = events[2], events[1]
			case "missing commit":
				events = events[1:]
			case "unexpected parent":
				events[1].Parents[0].SHA = baseSHA
			case "edited":
				events[3].Updated = observedTime.Add(time.Second)
			case "human":
				events[3].User.Type = "User"
			case "wrong request App":
				events[3].App.ID = 38
			}
			proof, err := pub.readyHistory(events, first.SHA, TrialWriteIntent{Operation: "ready"}, observedTime.Add(-time.Minute), observedTime)
			switch name {
			case "exact", "automatic", "lost reply":
				if err != nil || proof.Event != 50 || (proof.CodeRequest == 41) != (name != "automatic") || (proof.SecurityRequest == 42) != (name == "exact") {
					t.Fatal(proof, err)
				}
			default:
				if err == nil || proof != (ReadyReceipt{}) {
					t.Fatal("ambiguous event accepted", proof)
				}
			}
		})
	}
}
