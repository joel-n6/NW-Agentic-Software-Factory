package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func checkRepairOpen(t *testing.T, e contracts.Enrollment, a DelegatedTarget, rules []map[string]any) {
	t.Helper()
	a.Pull.PullID, a.Pull.PullNumber = 0, 0
	pub := TrialPublisher{Target: a, Installation: AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 37, InstallationID: 4, AccountID: 20}, Guard: func(context.Context) error { return nil }}
	marker := contracts.SHA256([]byte("first handoff"))
	body, err := RepairDraftBody(pub.WriteScope(), marker)
	if err != nil {
		t.Fatal(err)
	}
	intent := TrialWriteIntent{TrialWriteScope: pub.WriteScope(), Operation: "draft", Head: a.Pull.Head, RequestSHA256: contracts.SHA256(body)}
	for _, name := range []string{"exact", "changed issue", "changed user", "closed", "different base", "missing rule", "quota", "partial", "used", "moved", "wrong parent", "other file", "another file", "changed marker", "changed target", "revoked"} {
		t.Run("original draft/"+name, func(t *testing.T) {
			test := pub
			request := intent
			if name == "changed target" {
				request.Head = baseSHA
			}
			stamp := marker
			if name == "changed marker" {
				stamp = contracts.SHA256(body)
			}
			calls := 0
			test.Guard = func(context.Context) error {
				calls++
				if name == "revoked" && calls == 2 {
					return errors.New("revoked")
				}
				return nil
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected write")
				}
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example","archived":false,"disabled":false,"private":false,"visibility":"public"}`)
				case testRepo + "/issues/15":
					user, state, criteria := "author", "open", "requested change"
					if name == "changed issue" {
						criteria += "!"
					}
					if name == "changed user" {
						user = "other"
					}
					if name == "closed" {
						state = "closed"
					}
					fmt.Fprintf(w, `{"state":%q,"number":15,"body":%q,"user":{"id":12,"type":"User","login":%q}}`, state, criteria, user)
				case testRepo + "/branches/" + TrialBase:
					sha := baseSHA
					if name == "different base" {
						sha = headSHA
					}
					fmt.Fprintf(w, `{"name":%q,"protected":true,"commit":{"sha":%q}}`, TrialBase, sha)
				case testRepo + "/rules/branches/" + TrialBase:
					checks := rules
					if name == "missing rule" {
						checks = checks[:6]
					}
					raw, _ := json.Marshal(checks)
					fmt.Fprintf(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":["merge"],"required_approving_review_count":0,"require_last_push_approval":false,"required_review_thread_resolution":true}},{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":%s}}]`, raw)
				case testRepo + "/commits/" + headSHA:
					parent, file := baseSHA, e.Delivery.File
					if name == "wrong parent" {
						parent = headSHA
					}
					if name == "other file" {
						file = "docs/trials/another.py"
					}
					files := []delegatedFile{{Name: file, Status: "modified", Patch: "@@", Changes: 2}}
					if name == "another file" {
						files = append(files, files[0])
					}
					raw, _ := json.Marshal(files)
					fmt.Fprintf(w, `{"sha":%q,"parents":[{"sha":%q}],"files":%s}`, headSHA, parent, raw)
				case testRepo + "/pulls":
					if r.URL.RequestURI() != testRepo+pullsForHead(a.Repository.Owner, intent.Branch) {
						t.Error("wrong inventory scope")
					}
					switch name {
					case "quota":
						http.Error(w, "quota", 429)
						return
					case "partial":
						w.Header().Set("Link", "next")
					case "used":
						fmt.Fprint(w, `[{"id":48,"number":3}]`)
						return
					}
					fmt.Fprint(w, "[]")
				case testRepo + "/git/ref/heads/" + intent.Branch:
					sha := headSHA
					if name == "moved" {
						sha = baseSHA
					}
					fmt.Fprintf(w, `{"ref":"refs/heads/%s","object":{"sha":%q,"type":"commit"}}`, intent.Branch, sha)
				default:
					t.Error(r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			now := func() time.Time { return observedTime }
			target, raw, err := test.repairDraftPreflight(t.Context(), &probe{client: server.Client(), origin: server.URL, now: now}, e, request, stamp, now)
			if name != "exact" {
				if err == nil || len(raw) > 0 || target != (Target{}) {
					t.Fatal("accepted changed draft")
				}
				return
			}
			var decoded struct {
				Draft                   bool
				Title, Head, Base, Body string
			}
			if err != nil || target.HeadSHA != headSHA || target.CheckAppID != 15368 || target.CheckName != "check" || string(raw) != string(body) ||
				json.Unmarshal(raw, &decoded) != nil || !decoded.Draft || decoded.Title != repairTitle || decoded.Body != repairMarker(marker) || decoded.Head != intent.Branch || decoded.Base != TrialBase {
				t.Fatalf("invalid draft: %v", err)
			}
		})
	}
}

func TestRepairDraftOneShot(t *testing.T) {
	for _, name := range []string{"confirmed", "lost", "expired", "guard changed"} {
		t.Run(name, func(t *testing.T) {
			claims, sends := 0, 0
			intent := TrialWriteIntent{Operation: "draft"}
			hold := errors.New("hold")
			pub := TrialPublisher{
				Reserve: func(i TrialWriteIntent) error {
					if i != intent || claims != 0 {
						return hold
					}
					claims++
					return nil
				},
				Guard: func(context.Context) error {
					if name == "guard changed" {
						return hold
					}
					return nil
				},
			}
			expires := time.Now().Add(time.Minute)
			if name == "expired" {
				expires = time.Now().Add(-time.Second)
			}
			send := func() error {
				sends++
				if name == "lost" {
					return errPullReplyLost
				}
				return nil
			}
			err := pub.sendRepairDraft(t.Context(), intent, expires, send)
			if (err == nil) != (name == "confirmed") || pub.sendRepairDraft(t.Context(), intent, expires, send) == nil {
				t.Fatal("unexpected result")
			}
			want := 1
			if name == "expired" || name == "guard changed" {
				want = 0
			}
			if sends != want || claims != 1 {
				t.Fatalf("%d claims %d sends", claims, sends)
			}
		})
	}
}
