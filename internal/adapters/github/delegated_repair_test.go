package github

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDelegatedRepairReadback(t *testing.T) {
	e, pr := inputs(t)
	target := DelegatedTarget{Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
		Pull:  contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA},
		Issue: 15, Submitter: contracts.GitHubReviewer{ID: 12, Login: "author"}, PublisherBotID: 99, Branch: TrialBase, Strategy: "merge", Directory: "docs/example", Criteria: contracts.SHA256([]byte("requested change")),
		Profiles: contracts.ReviewProfiles{Solo: true, Code: contracts.ReviewCheck{Name: "Codex code review", AppID: 42}, Security: contracts.ReviewCheck{Name: "Codex Security", AppID: 42}}}
	expected := delegatedChecks(target.Profiles)
	var rules []map[string]any
	var runs []checkRun
	for i, c := range expected {
		rules = append(rules, map[string]any{"context": c.Name, "integration_id": c.AppID})
		if i < 4 {
			r := checkRun{ID: uint64(i + 1), HeadSHA: headSHA, Name: c.Name, Status: "completed", Conclusion: "success", CompletedAt: &observedTime}
			r.App.ID = c.AppID
			runs = append(runs, r)
		}
	}

	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pin := contracts.SHA256([]byte("fixture"))
	e.Delivery = &contracts.DeliveryTarget{ConfigSHA256: pin, TaskSHA256: pin, File: "docs/example/a.md", RepairGrant: contracts.DraftRepairGrant{
		Version: 1, ManifestSHA256: pin, Repository: target.Repository, Issue: target.Issue, CriteriaSHA256: target.Criteria, SettingsRevision: pin, CorrectionSHA256: pin, Check: expected[0], Attempts: 2, Service: contracts.LocalReviewAuthority{Principal: "repair-service", PublicKey: base64.StdEncoding.EncodeToString(pub)}}}
	e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
	if err := e.Validate(observedTime); err != nil {
		t.Fatal(err)
	}
	if _, err := ObserveDelegatedRepair(t.Context(), target, e, pin); err == nil {
		t.Fatal("accepted anonymous read")
	}
	checkRepairDraftRecovery(t, e, target, pin)
	checkRepairPushBinding(t, e, target, pr)
	branch := trialBranch(target.Issue)
	body := strings.NewReplacer("fixture/change", branch, "main", TrialBase).Replace(wirePR())
	var link pull
	if err := json.Unmarshal([]byte(body), &link); err != nil {
		t.Fatal(err)
	}
	for i := range runs {
		runs[i].PullRequests = []pull{link}
	}
	runs[0].Conclusion = "failure"
	for _, test := range []string{"ready recovery", "green", "reordered", "unlinked success", "changed success", "missing success", "valid", "enrolled python", "quota", "stale head", "foreign producer", "another failure", "rerun", "wrong pull", "no pull", "skipped", "review", "different failure", "missing rule", "changed criteria", "inline comment", "wrong author", "different file", "security failure"} {
		t.Run(test, func(t *testing.T) {
			e, target := e, target
			if test == "enrolled python" || test == "ready recovery" {
				target.Directory = "docs/trials"
				delivery := *e.Delivery
				delivery.File = "docs/trials/percent.py"
				check := contracts.PythonCLICheck{SchemaVersion: contracts.Version, File: delivery.File, Cases: []contracts.PythonCLICase{{Stdin: "101\n", ExpectedStdout: "100\n"}}}
				digest, err := check.Digest()
				if err != nil {
					t.Fatal(err)
				}
				task := contracts.PublicFileTask{SchemaVersion: contracts.Version, File: delivery.File, CheckSHA256: digest, Instructions: "Clamp the percentage.", PreimageSHA256: pin}
				if err := task.Validate(); err != nil {
					t.Fatal(err)
				}
				delivery.TaskSHA256, err = contracts.Digest(task)
				if err != nil {
					t.Fatal(err)
				}
				e.Delivery = &delivery
				e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, delivery)
				if test == "enrolled python" {
					checkRepairOpen(t, e, target, rules)
				}
			}
			var ready atomic.Bool
			var later atomic.Value
			reads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected mutation")
				}
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example","archived":false,"disabled":false,"private":false,"visibility":"public"}`)
				case testRepo + "/branches/" + TrialBase:
					fmt.Fprintf(w, `{"name":%q,"protected":true,"commit":{"sha":%q}}`, TrialBase, baseSHA)
				case testRepo + "/git/ref/heads/" + branch:
					if test == "stale head" && reads > 0 {
						http.Error(w, "missing", 404)
						return
					}
					fmt.Fprintf(w, `{"ref":"refs/heads/%s","object":{"sha":%q,"type":"commit"}}`, branch, headSHA)
				case testRepo + "/rules/branches/" + TrialBase:
					raw, _ := json.Marshal(rules)
					if test == "missing rule" {
						raw, _ = json.Marshal(rules[:6])
					}
					fmt.Fprintf(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":["merge"],"required_approving_review_count":0,"require_last_push_approval":false,"required_review_thread_resolution":true}},{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":%s}}]`, raw)
				case testRepo + "/issues/3/timeline":
					fmt.Fprintf(w, `[{"event":"committed","sha":%q,"parents":[{"sha":%q}]},{"id":400,"event":"ready_for_review","actor":{"id":99,"type":"Bot"},"created_at":%q}]`, headSHA, baseSHA, observedTime.Format(time.RFC3339))
				case testRepo + "/pulls/3":
					body := body
					if ready.Load() {
						body = strings.Replace(body, `"draft":true`, `"draft":false`, 1)
						body = strings.Replace(body, "{", fmt.Sprintf(`{"node_id":"PR_fixture","title":%q,"body":%q,`, repairTitle, repairMarker(pin)), 1)
					}
					id, comments := 99, 0
					if test == "wrong author" {
						id++
					}
					if test == "inline comment" {
						comments++
					}

					fmt.Fprint(w, strings.Replace(body, "{", fmt.Sprintf(`{"changed_files":1,"comments":0,"created_at":%q,"review_comments":%d,"user":{"id":%d,"type":"Bot"},`, observedTime.Add(-time.Minute).Format(time.RFC3339), comments, id), 1))
				case testRepo + "/issues/15":
					body := "requested change"
					if test == "changed criteria" {
						body = "new criteria"
					}
					fmt.Fprintf(w, `{"state":"open","number":15,"body":%q,"user":{"id":12,"type":"User","login":"author"}}`, body)
				case testRepo + "/pulls/3/reviews":
					if test == "review" {
						fmt.Fprint(w, "[{}]")
						return
					}
					fmt.Fprint(w, "[]")
				case testRepo + "/pulls/3/files":
					if test == "different file" {
						fmt.Fprint(w, "[]")
						return
					}
					fmt.Fprintf(w, `[{"filename":%q,"changes":2,"status":"modified","patch":"@@"}]`, e.Delivery.File)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					rows := append([]checkRun(nil), runs...)

					reads++
					switch test {
					case "green", "reordered", "ready recovery":
						rows[0].Conclusion = "success"
						if test == "reordered" && reads > 1 {
							rows[0], rows[1] = rows[1], rows[0]
						}
					case "unlinked success":
						rows[2].PullRequests = nil
					case "changed success":
						if reads > 1 {
							rows[2].ID += 100
						}
					case "missing success":
						rows = rows[:3]
					case "quota":
						http.Error(w, "quota", 429)
						return
					case "foreign producer":
						rows[0].App.ID++
					case "another failure":
						rows[1].Conclusion = "failure"
					case "rerun":
						c := rows[0]
						c.ID += 100
						rows = append(rows, c)
					case "no pull":
						rows[0].PullRequests = nil
					case "wrong pull":
						other := link
						other.Number++
						rows[0].PullRequests = []pull{other}
					case "skipped":
						rows[0].Conclusion = "skipped"
					case "different failure":
						if reads > 1 {
							rows[0].ID += 100
						}
					case "security failure":
						c := rows[0]
						c.ID += 100
						c.App.ID = expected[5].AppID
						c.Name = expected[5].Name
						rows = append(rows, c)
					}
					if mode, _ := later.Load().(string); mode != "" {
						rows = withLaterChecks(rows, expected, mode, pin)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(rows), "check_runs": rows})
				case testRepo + "/commits/" + headSHA + "/check-suites":
					fmt.Fprint(w, `{"total_count":1}`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			now := func() time.Time { return observedTime }
			result, err := observeDraftCI(t.Context(), &probe{client: server.Client(), origin: server.URL, now: now}, target, e, pin, now)
			got, failureErr := result.failureOnly(err)
			if test == "ready recovery" {
				if err != nil {
					t.Fatal(err)
				}
				pub := TrialPublisher{Target: target, Installation: AppInstallationTarget{AppID: 37}, Guard: func(context.Context) error { return nil }}
				plan, err := pub.readyPlan(result, pin, "PR_fixture")
				if err != nil {
					t.Fatal(err)
				}
				probe := &probe{client: server.Client(), origin: server.URL, now: now}
				confirm := func(i TrialWriteIntent) (ReadyReceipt, error) {
					return pub.reconcileReady(t.Context(), probe, e, result, pin, headSHA, i, e.IssuedAt, now)
				}
				if _, err := confirm(plan.Intent); err == nil {
					t.Fatal("still a draft")
				}
				ready.Store(true)
				for _, mode := range []string{"code", "code and security", "all", "other producer", "duplicate id", "wrong head", "failed review", "changed CI", "invalid external id", "unlinked", "no timestamp", "duplicate role", "unknown", "zero id", "other statement", "reordered", "gap", "before ready"} {
					later.Store(mode)
					proof, err := confirm(plan.Intent)
					valid := mode == "code" || mode == "code and security" || mode == "all" || mode == "reordered"
					if (err == nil) != valid || valid && (proof.Event != 400 || proof.Intent != plan.Intent) {
						t.Errorf("ready readback with later checks %s: %v", mode, err)
					}
				}
				later.Store("")
				receipt, err := confirm(plan.Intent)
				if err != nil || receipt.Event != 400 || receipt.Intent != plan.Intent {
					t.Fatal(receipt, err)
				}
				window := RepairReviewWindow{CI: result, Marker: pin, First: headSHA, Reserved: e.IssuedAt, Ready: receipt}
				status, err := pub.inspectRepairRequests(t.Context(), probe, e, window, now)
				if err != nil || status.Ready != receipt || status.Done || status.Next.Operation != "request-code" || status.Next.Head != headSHA {
					t.Fatal("missing initial request", status, err)
				}
				window.Ready.CodeRequest = 19
				if _, err := pub.inspectRepairRequests(t.Context(), probe, e, window, now); err == nil {
					t.Fatal("lost request allowed")
				}
				window.Ready = receipt
				window.Ready.Event++
				if _, err := pub.inspectRepairRequests(t.Context(), probe, e, window, now); err == nil {
					t.Fatal("changed ready event")
				}
				changed := plan.Intent
				changed.RequestSHA256 = pin
				if _, err := confirm(changed); err == nil {
					t.Fatal("other reservation")
				}
			} else if test == "green" || test == "reordered" {
				if err != nil || failureErr == nil || got != (contracts.DraftRepairFeedback{}) || result.Failure != (contracts.DraftRepairFeedback{}) || !contracts.IsDigest(result.ChecksSHA256) || result.Pull != target.Pull || result.PublicationSHA256 != pin || reads != 2 {
					t.Fatal(result, err)
				}
			} else if test == "valid" || test == "enrolled python" {
				if failureErr != nil || !contracts.IsDigest(result.ChecksSHA256) {
					t.Fatal(result, failureErr)
				}
				if err != nil || got.EvidenceID != "1" || got.HeadRevision != headSHA || got.PublicationSHA256 != pin || !contracts.IsDigest(got.EvidenceSHA256) {
					t.Fatalf("feedback %+v: %v", got, err)
				}
			} else if err == nil || result != (DraftCI{}) || got != (contracts.DraftRepairFeedback{}) {
				t.Fatal("unexpected evidence", got)
			}
		})
	}
}

func TestRepairFilesDoNotExtendAcceptance(t *testing.T) {
	const dir = "docs/trials"
	const file = dir + "/percent.py"
	f := delegatedFile{Name: file, Status: "modified", Changes: 1, Patch: "@@"}
	if delegatedFiles(dir, 1, []delegatedFile{f}) {
		t.Fatal("Python entered the Markdown approval path")
	}
	accepts := repairFiles(file)
	if !accepts(dir, 1, []delegatedFile{f}) || accepts(dir, 2, []delegatedFile{f}) || accepts(dir, 1, []delegatedFile{f, f}) ||
		accepts("docs", 1, []delegatedFile{f}) || repairFiles(dir+"/other.py")(dir, 1, []delegatedFile{f}) {
		t.Fatal("expected one exact enrolled file")
	}
	for _, mutate := range []func(*delegatedFile){
		func(f *delegatedFile) { f.Name = "docs/trials-old/percent.py" },
		func(f *delegatedFile) { f.Name = dir + "/../percent.py" },
		func(f *delegatedFile) { f.Name = dir + "/percent.sh" },
		func(f *delegatedFile) { f.Status = "added" },
		func(f *delegatedFile) { f.Previous = "other.py" },
		func(f *delegatedFile) { f.Changes = 101 },
		func(f *delegatedFile) { f.Changes = 0 },
		func(f *delegatedFile) { f.Patch = "" },
	} {
		bad := f
		mutate(&bad)
		if repairFiles(bad.Name)(dir, 1, []delegatedFile{bad}) {
			t.Fatal("accepted unexpected modification", bad)
		}
	}
}

func withLaterChecks(rows []checkRun, expected [7]contracts.ReviewCheck, mode, pin string) []checkRun {
	count := 3
	if mode == "code" {
		count = 1
	} else if mode == "code and security" {
		count = 2
	}
	for i, c := range expected[4:] {
		if i >= count {
			break
		}
		run := rows[0]
		run.ID = uint64(i + 10)
		run.Name, run.App.ID = c.Name, c.AppID
		run.ExternalID = reviewCheckPayload(c.Name, headSHA, []string{"code", "security", "policy"}[i], pin, "accepted").ExternalID
		rows = append(rows, run)
	}
	switch mode {
	case "other producer":
		rows[4].App.ID++
	case "duplicate id":
		rows[5].ID = rows[0].ID
	case "wrong head":
		rows[6].HeadSHA = baseSHA
	case "failed review":
		rows[4].Conclusion = "failure"
	case "changed CI":
		rows[0].ID += 100
	case "invalid external id":
		rows[6].ExternalID = "unknown"
	case "unlinked":
		rows[4].PullRequests = nil
	case "no timestamp":
		rows[6].CompletedAt = nil
	case "duplicate role":
		rows = rows[:6]
		rows[5] = rows[4]
		rows[5].ID++
	case "unknown":
		rows[5].Name = "other"
	case "zero id":
		rows[4].ID = 0
	case "other statement":
		rows[4].ExternalID = "nwaf-review-code-" + contracts.SHA256([]byte("other"))
	case "reordered":
		rows[4], rows[6] = rows[6], rows[4]
	case "gap":
		rows = append(rows[:4], rows[5:]...)
	case "before ready":
		before := observedTime.Add(-time.Minute)
		rows[4].CompletedAt = &before
	}

	return rows
}
