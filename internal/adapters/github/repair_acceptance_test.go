package github

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRepairObserverReadScope(t *testing.T) {
	b := readerFixture()
	path := "/repos/fixture/example/contents/" + contracts.RepairTrialFile + "?ref="
	if b.allows(path + headSHA) {
		t.Fatal("legacy reader gained a new path")
	}
	b.RepairFile = contracts.RepairTrialFile
	if !b.valid() || !b.allows(path+headSHA) {
		t.Fatal("exact grant denied")
	}
	for _, other := range []string{path + "main", path + headSHA + "&more=1", strings.Replace(path, "percent.py", "other.py", 1) + headSHA} {
		if b.allows(other) {
			t.Fatal("accepted another read")
		}
	}
	b.RepairFile = "docs/trials/other.py"
	if b.valid() || b.allows(path+headSHA) {
		t.Fatal("different file enrolled")
	}
}

func TestRepairObserver(t *testing.T) {
	e, pr := inputs(t)
	task, _, err := contracts.RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := contracts.Digest(task)
	if err != nil {
		t.Fatal(err)
	}
	target := DelegatedTarget{Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
		Pull:  contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA},
		Issue: 15, Submitter: contracts.GitHubReviewer{ID: 12, Login: "author"}, PublisherBotID: 99, Branch: TrialBase, Strategy: "merge", Directory: "docs/trials", Criteria: contracts.SHA256(raw)}
	if _, err := AcceptRepairTrial(t.Context(), target, pin); err == nil {
		t.Fatal("accepted unsigned reader")
	}
	branch := trialBranch(target.Issue)
	middle := strings.Repeat("8", len(headSHA))
	for _, name := range []string{"original", "corrected", "wrong policy", "changed issue", "different author", "extra commit", "merge commit", "disconnected", "changed base", "stale head", "extra file", "reverted extra file", "mode", "wrong preimage", "extra code", "off by one", "truncated", "quota", "unequal blob", "empty repair"} {
		t.Run(name, func(t *testing.T) {
			count := 2
			if name == "original" {
				count = 1
			}
			if name == "extra commit" {
				count = 3
			}
			var issueReads, refReads atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || name == "wrong policy" {
					t.Error("unexpected request")
				}
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example","archived":false,"disabled":false,"private":false,"visibility":"public"}`)
				case testRepo + "/branches/" + TrialBase:
					fmt.Fprintf(w, `{"name":%q,"protected":true,"commit":{"sha":%q}}`, TrialBase, baseSHA)
				case testRepo + "/rules/branches/" + TrialBase:
					fmt.Fprint(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":["merge"]}}]`)
				case testRepo + "/git/ref/heads/" + branch:
					rev := headSHA
					if refReads.Add(1) > 1 && name == "stale head" {
						rev = middle
					}
					fmt.Fprintf(w, `{"ref":"refs/heads/%s","object":{"sha":%q,"type":"commit"}}`, branch, rev)
				case testRepo + "/pulls/3":
					body := strings.NewReplacer("fixture/change", branch, "main", TrialBase, `"draft":true`, `"draft":false`).Replace(wirePR())
					fmt.Fprint(w, strings.Replace(body, "{", fmt.Sprintf(`{"commits":%d,"changed_files":1,"user":{"id":99,"type":"Bot"},`, count), 1))
				case testRepo + "/issues/15":
					body := string(raw)
					if issueReads.Add(1) > 1 && name == "changed issue" {
						body += " "
					}
					id := 12
					if name == "different author" {
						id++
					}
					fmt.Fprintf(w, `{"number":15,"state":"open","body":%q,"user":{"id":%d,"login":"author","type":"User"}}`, body, id)
				case testRepo + "/commits/" + headSHA, testRepo + "/commits/" + middle:
					sha := strings.TrimPrefix(r.URL.Path, testRepo+"/commits/")
					parent := baseSHA
					if sha == headSHA && count == 2 && name != "disconnected" {
						parent = middle
					}
					if sha == middle && name == "changed base" {
						parent = headSHA
					}
					parents := []map[string]string{{"sha": parent}}
					if name == "merge commit" {
						parents = append(parents, parents[0])
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"sha": sha, "parents": parents})
				case testRepo + "/git/trees/" + baseSHA, testRepo + "/git/trees/" + middle, testRepo + "/git/trees/" + headSHA:
					sha := strings.TrimPrefix(r.URL.Path, testRepo+"/git/trees/")
					entry := trialEntry{Type: "blob", Mode: "100644", SHA: sha, Path: task.File}
					if name == "mode" && sha == headSHA {
						entry.Mode = "100755"
					}
					if name == "empty repair" && sha == middle {
						entry.SHA = headSHA
					}
					tree := []trialEntry{entry}
					if name == "extra file" && sha == headSHA || name == "reverted extra file" && sha == middle {
						tree = append(tree, trialEntry{Type: "blob", Path: "extra", Mode: "100644", SHA: middle})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"truncated": name == "truncated", "tree": tree})
				case testRepo + "/contents/" + task.File:
					sha := r.URL.Query().Get("ref")
					source := contracts.RepairTrialBase
					if sha == headSHA {
						source = "def clamp_percent(value):\n    return min(100, max(0, value))\n"
						switch name {
						case "quota":
							http.Error(w, "quota", 429)
							return
						case "extra code":
							source += "print('extra')\n"
						case "off by one":
							source = strings.Replace(source, "100", "99", 1)
						case "unequal blob":
							sha = middle
						case "original":
							source = "def clamp_percent(value):\n    return max(0, min(100, value))\n"
						}
					} else if name == "wrong preimage" {
						source += "\n"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"type": "file", "path": task.File, "sha": sha, "encoding": "base64", "size": len(source), "content": base64.StdEncoding.EncodeToString([]byte(source))})
				default:
					t.Errorf("unexpected %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			server := httptest.NewServer(handler)
			defer server.Close()
			taskPin := pin
			if name == "wrong policy" {
				taskPin = contracts.SHA256([]byte("other"))
			}
			result, err := acceptRepairTrial(t.Context(), &probe{origin: server.URL, client: server.Client()}, target, taskPin)
			if name == "original" || name == "corrected" {
				if err != nil || !contracts.IsDigest(result) || issueReads.Load() != 2 || refReads.Load() != 2 {
					t.Fatal(result, err)
				}
				checkAcceptedRepairReview(t, target, handler, pin, result, count, middle)
			} else if err == nil || result != "" {
				t.Fatal("unexpected approval", result)
			}
		})
	}
}
