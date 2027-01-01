package github

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Exercise the actual reader protocol and allowlist without a network client.
type repairIntakeReader struct {
	trialRequests
	binding      ReaderBinding
	issueReads   int
	paginated    string
	sentPage     bool
	onSecondRead func()
	paths        []string
}

func (r *repairIntakeReader) Write(data []byte) (int, error) {
	var msg readMessage
	if json.Unmarshal(data, &msg) != nil || !r.binding.allows(msg.Path) {
		return 0, fmt.Errorf("out-of-scope read")
	}
	r.paths = append(r.paths, msg.Path)
	if strings.HasSuffix(msg.Path, fmt.Sprintf("/issues/%d", r.binding.Issue)) {
		r.issueReads++
		if r.issueReads == 2 {
			r.onSecondRead()
		}
	}
	if msg.Path == r.paginated && r.paginated != "" {
		r.reads++
		r.sentPage = true
		return len(data), json.NewEncoder(&r.replies).Encode(readResult{
			Data: []byte("[]"), Links: []string{`<https://api.github.com/next>; rel="next"`},
		})
	}
	return r.trialRequests.Write(data)
}

func TestRepairIntake(t *testing.T) {
	key, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	task, _, err := contracts.RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	digest := func(v any) string {
		t.Helper()
		hash, err := contracts.Digest(v)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	for _, name := range []string{
		"current", "no service", "other repository", "revoked reader", "expired", "changed manifest", "wrong check", "wrong file", "changed task", "wrong base", "wrong scope", "wrong issue", "wrong criteria", "prior head",
		"non-task with matching digest", "different instructions", "extra field", "duplicate file", "wrong author", "closed", "issue replaced by PR", "edited during read",
		"absent file", "symbolic link", "truncated tree", "incorrect preimage", "stale blob", "moved base", "missing policy check",
		"wrong producer", "prior PR", "existing ref", "partial ref inventory", "partial PR inventory", "inventory unavailable", "cancelled during read",
		"handoff current", "handoff prior PR", "handoff existing ref", "handoff inventory unavailable", "handoff no opt-in",
		"handoff no service", "handoff revoked reader", "handoff wrong scope", "handoff moved base", "handoff incorrect preimage",
		"handoff different instructions", "handoff edited during read", "handoff expired", "handoff cancelled during read",
	} {
		t.Run(name, func(t *testing.T) {
			name, handoff := strings.CutPrefix(name, "handoff ")
			b := readerFixture()
			b.RepairFile = task.File
			e, _ := inputs(t)
			now := observedTime
			m := contracts.Manifest{
				SchemaVersion: contracts.Version, Scope: e.Scope, EpochID: e.EpochID, BaseRevision: e.BaseRevision,
				TaskID: "percent", SubmissionID: "original", IssuedAt: now, DeliverCandidate: true,
			}
			profiles := contracts.ReviewProfiles{
				Solo: true, Code: contracts.ReviewCheck{Name: "Codex code review", AppID: 42},
				Security: contracts.ReviewCheck{Name: "Codex Security", AppID: 42},
			}
			body := string(raw)
			switch name {
			case "non-task with matching digest":
				body = "Clamp the percentage."
			case "different instructions":
				other := task
				other.Instructions = "Perform a different task."
				changed, err := json.Marshal(other)
				if err != nil {
					t.Fatal(err)
				}
				body = string(changed)
			case "duplicate file":
				// The digest matches the submitted bytes and the file value is
				// unchanged. Only strict decoding can reject the duplicate.
				body = strings.TrimSuffix(body, "}") + fmt.Sprintf(`,"file":%q}`, task.File)
			case "extra field":
				body = strings.TrimSuffix(body, "}") + ",\"other\":true}"
			}
			target := DelegatedTarget{
				Repository: b.Repository, Issue: b.Issue, Criteria: contracts.SHA256([]byte(body)),
				Branch: TrialBase, Strategy: "merge", Directory: "docs/trials",
				Submitter: contracts.GitHubReviewer{Login: "submitter", ID: 7}, PublisherBotID: 8,
				Profiles: profiles, Pull: contracts.ReviewPullIdentity{Scope: e.Scope, Base: e.BaseRevision},
			}
			pin := contracts.SHA256([]byte("fixture"))
			g := contracts.DraftRepairGrant{
				Version: 1, ManifestSHA256: digest(m), Issue: b.Issue, Repository: b.Repository,
				CriteriaSHA256: target.Criteria, SettingsRevision: pin, CorrectionSHA256: pin, Attempts: 2,
				Check:   delegatedChecks(profiles)[0],
				Service: contracts.LocalReviewAuthority{Principal: "fixture-service", PublicKey: base64.StdEncoding.EncodeToString(key)},
			}
			if handoff && name != "no opt-in" {
				mode := contracts.HandoffOriginalOnly
				if name == "prior PR" || name == "existing ref" {
					mode = contracts.HandoffOriginalAndCorrected
				}
				g.LocalHandoff = contracts.LocalHandoffOptIn{Version: 1, Mode: mode}
			}
			delivery := contracts.DeliveryTarget{File: task.File, ConfigSHA256: pin, TaskSHA256: digest(task), RepairGrant: g}
			user := map[string]any{"type": "User", "login": target.Submitter.Login, "id": target.Submitter.ID}
			issue := map[string]any{"state": "open", "number": b.Issue, "body": body, "user": user}
			branch := map[string]any{"name": TrialBase, "protected": true, "commit": map[string]string{"sha": e.BaseRevision}}
			entry := trialEntry{Path: task.File, Mode: "100644", Type: "blob", SHA: headSHA}
			contents := contracts.RepairTrialBase
			var checks []map[string]any
			for _, c := range delegatedChecks(profiles) {
				checks = append(checks, map[string]any{"context": c.Name, "integration_id": c.AppID})
			}
			switch name {
			case "revoked reader":
				b.RepairFile = ""
			case "wrong check":
				delivery.RepairGrant.Check.AppID++
			case "wrong file":
				delivery.File = "docs/trials/other.py"
			case "changed task":
				delivery.TaskSHA256 = pin
			case "changed manifest":
				m.SubmissionID = "replacement"
			case "wrong scope":
				target.Pull.Scope.ProjectID = "other"
			case "wrong issue":
				target.Issue++
			case "wrong criteria":
				target.Criteria = pin
			case "prior head":
				target.Pull.Head = headSHA
			case "wrong base":
				target.Pull.Base = headSHA
			case "wrong author":
				user["id"] = 99
			case "closed":
				issue["state"] = "closed"
			case "issue replaced by PR":
				issue["pull_request"] = map[string]any{}
			case "absent file":
				entry.Path = TrialFile
			case "symbolic link":
				entry.Mode = "120000"
			case "incorrect preimage":
				contents += "\n"
			case "stale blob":
				entry.SHA = baseSHA
			case "moved base":
				branch["commit"] = map[string]string{"sha": headSHA}
			case "missing policy check":
				checks = checks[:6]
			case "wrong producer":
				checks[4]["integration_id"] = 15368
			}
			e.Delivery = &delivery
			e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, delivery)
			rules := []map[string]any{
				{"type": "pull_request", "parameters": map[string]any{"allowed_merge_methods": []string{"merge"}, "required_approving_review_count": 0, "require_last_push_approval": false, "required_review_thread_resolution": true}},
				{"type": "required_status_checks", "parameters": map[string]any{"strict_required_status_checks_policy": true, "required_status_checks": checks}},
			}
			ref := testRepo + matchingTrialRefs(b.Issue)
			pulls := testRepo + pullsForHead(b.Repository.Owner, trialBranch(b.Issue))
			routes := map[string]any{
				testRepo: map[string]any{"id": b.Repository.ID, "full_name": "fixture/example", "private": false, "archived": false, "disabled": false, "visibility": "public"},
				fmt.Sprintf("%s/issues/%d", testRepo, b.Issue):                              issue,
				testRepo + "/branches/" + url.PathEscape(TrialBase):                         branch,
				testRepo + "/rules/branches/" + url.PathEscape(TrialBase) + "?per_page=100": rules,
				testRepo + "/git/trees/" + baseSHA + "?recursive=1":                         map[string]any{"truncated": name == "truncated tree", "tree": []trialEntry{entry}},
				testRepo + "/contents/" + task.File + "?ref=" + baseSHA:                     map[string]any{"type": "file", "path": task.File, "sha": headSHA, "encoding": "base64", "size": len(contents), "content": base64.StdEncoding.EncodeToString([]byte(contents))},
				ref: []any{}, pulls: []any{},
			}
			switch name {
			case "prior PR":
				routes[pulls] = []map[string]any{{"number": 3, "id": 4}}
			case "existing ref":
				routes[ref] = []map[string]any{{"ref": "refs/heads/" + trialBranch(b.Issue)}}
			case "inventory unavailable":
				delete(routes, ref)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reader := repairIntakeReader{trialRequests: trialRequests{routes: routes}, binding: b, onSecondRead: func() {
				switch name {
				case "edited during read":
					issue["body"] = body + " "
				case "expired":
					now = e.ExpiresAt
				case "cancelled during read":
					cancel()
				}
			}}
			switch name {
			case "partial ref inventory":
				reader.paginated = ref
			case "partial PR inventory":
				reader.paginated = pulls
			}
			r := reviewReader{root: testRepo, service: &readPipe{send: &reader, recv: bufio.NewReader(&reader.replies), output: io.NopCloser(&reader.replies)}}
			if name == "other repository" {
				r.root += "-other"
			}
			if name == "no service" {
				r.service = nil
			}
			if name == "no service" && (CheckRepairIntake(ctx, target, e, m) == nil || CheckRepairHandoffIssue(ctx, target, e, m) == nil) {
				t.Fatal("accepted anonymous verification")
			}
			ctx = context.WithValue(ctx, reviewReadKey{}, r)
			clock := func() time.Time { return now }
			var err error
			if handoff {
				err = checkRepairTask(ctx, target, e, m, clock, false)
				for _, requested := range reader.paths {
					if requested == ref || requested == pulls {
						t.Fatalf("local handoff read the publication inventory: %s", requested)
					}
				}
			} else {
				err = checkRepairIntake(ctx, target, e, m, clock)
			}
			if reader.paginated != "" && !reader.sentPage {
				t.Fatal("did not reach the paginated inventory")
			}
			want := name == "current" || handoff && (name == "prior PR" || name == "existing ref" || name == "inventory unavailable")
			if (err == nil) != want {
				t.Fatalf("result %v after %d reads", err, reader.reads)
			}
			switch name {
			case "no opt-in", "no service", "other repository", "wrong check", "changed task", "wrong file", "changed manifest", "wrong base", "wrong scope", "wrong issue", "wrong criteria", "prior head":
				if reader.reads != 0 {
					t.Fatal("invalid local binding reached the reader")
				}
			case "current", "edited during read", "expired", "cancelled during read":
				if reader.issueReads != 2 {
					t.Fatal("did not recheck the trusted submission")
				}
			}
		})
	}
}

func TestValidRepairHandoffSource(t *testing.T) {
	const minFirst = "def clamp_percent(value):\n    return min(100, max(0, value))\n"
	const maxFirst = "def clamp_percent(value):\n    return max(0,min(100,value))\n"
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"min first", contracts.RepairTrialBase, minFirst, true},
		{"max first", contracts.RepairTrialBase, maxFirst, true},
		{"different base", contracts.RepairTrialBase + "\n", minFirst, false},
		{"unchanged", contracts.RepairTrialBase, contracts.RepairTrialBase, false},
		{"wrong upper bound", contracts.RepairTrialBase, strings.Replace(minFirst, "100", "99", 1), false},
		{"extra statement", contracts.RepairTrialBase, minFirst + "print('side effect')\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidRepairHandoffSource(tc.before, tc.after); got != tc.want {
				t.Fatalf("source admitted %v, want %v", got, tc.want)
			}
		})
	}
}
