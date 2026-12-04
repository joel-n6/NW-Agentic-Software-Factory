package github

import (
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

func TestRepairFeedbackRequiresCurrentPublishedDraft(t *testing.T) {
	e, target := inputs(t)
	ids := DraftIDs{Number: target.DraftNumber, ID: target.DraftID}
	target.DraftID, target.DraftNumber = 0, 0
	target.HeadBranch, target.CheckName, target.CheckAppID = "factory-fixture/change", fixtureDraftCheck, fixtureCheckAppID
	approvedAt := observedTime.Add(-4 * time.Minute)
	expiresAt := approvedAt.Add(2 * time.Minute)
	target.Deadline = expiresAt
	created := approvedAt.Add(time.Minute)
	marker := contracts.SHA256([]byte("opaque fixture marker"))
	intent := DraftIntent{SchemaVersion: contracts.Version, Target: target, AppBotID: 101, Marker: marker}
	pin := contracts.SHA256([]byte("original draft approval"))
	dedicated := RepairCodeCheck{AppID: 773, Name: "Reviewed minutes behavior", AnnotationTitle: "large integer rounding boundary"}
	pr := strings.ReplaceAll(wirePR(), "fixture/change", target.HeadBranch)
	foreign := strings.NewReplacer(`"id":48`, `"id":51`, `"number":3`, `"number":6`, target.HeadBranch, "factory-fixture/other").Replace(pr)
	draft := strings.TrimSuffix(pr, "}") + fmt.Sprintf(
		`,"user":{"id":101,"type":"Bot"},"body":%q,"created_at":%q,"merge_commit_sha":%q}`,
		"external prose\n<!-- factory-draft-intent: "+marker+" -->\n", created.Format(time.RFC3339), newSHA)
	mergedCheck := strings.Replace(wireCheck(66, dedicated.AppID, "completed", "failure",
		fmt.Sprintf("%q", observedTime.Add(-time.Second).Format(time.RFC3339)), pr),
		`"head_sha":"`+headSHA+`"`, `"head_sha":"`+newSHA+`"`, 1)
	mergedCheck = strings.ReplaceAll(mergedCheck, "review / build", dedicated.Name)
	const checkPath = testRepo + "/commits/" + newSHA + "/check-runs"
	const mergeCommitPath = testRepo + "/git/commits/" + newSHA
	const reviewBody = "Inspect the rounding boundary."

	for _, tc := range []struct {
		name                                                                                    string
		review, wantOK                                                                          bool
		draftChange, checkChange, reviewChange                                                  string
		corruptFinalDraft, moveBranch, replaceCheckDuringRead                                   bool
		noPin, wrongApp, wrongCheck, wrongAssertion, noAnnotation, changedAnnotation, botReview bool
		changeFeedbackDuringReadback                                                            bool
		moveBaseDuringFinalFeedback, moveHeadDuringFinalFeedback, closeDraftDuringFinalFeedback bool
		moveBaseDuringFinalRepositoryRead                                                       bool
		staleMergeBase, changedReviewBody, missingReviewBody                                    bool
		otherHeadCheck, wantCode                                                                string
		refStatus                                                                               int
		rateHeaders                                                                             http.Header
		wantRetryAt                                                                             time.Time
		fullAnnotationPage                                                                      bool
		selectedMultiple                                                                        bool
	}{
		{name: "generated merge check", wantOK: true},
		{name: "full annotation page corroborated by the selected run", fullAnnotationPage: true, wantOK: true},
		{name: "unselected pre-draft check does not compete", otherHeadCheck: "pre-draft", wantOK: true},
		{name: "selected pre-draft check is stale", otherHeadCheck: "selected pre-draft", wantCode: contracts.CodeConflict},
		{name: "other current check competes", otherHeadCheck: "current", wantCode: contracts.CodeConflict},
		{name: "other draft sharing the commit does not compete", otherHeadCheck: "foreign", wantOK: true},
		{name: "unbound current check still competes", otherHeadCheck: "unbound", wantCode: contracts.CodeConflict},
		{name: "partially matching association still competes", otherHeadCheck: "partially matching", wantCode: contracts.CodeConflict},
		{name: "multi-draft current check still competes", otherHeadCheck: "multiple", wantCode: contracts.CodeConflict},
		{name: "selected check must belong exclusively to the approved draft", selectedMultiple: true, wantCode: contracts.CodeConflict},
		{name: "stable generated merge from an older base", staleMergeBase: true},
		{name: "current human change request", review: true, wantOK: true, noPin: true},
		{name: "review body changed without a new review ID", review: true, changedReviewBody: true},
		{name: "missing review body cannot prove the owner's version", review: true, missingReviewBody: true},
		{name: "legacy signal has no reviewed code check", noPin: true},
		{name: "GitHub Actions fixture signal cannot be pinned", wrongApp: true},
		{name: "another check name is outside authority", wrongCheck: true},
		{name: "ordinary failure without behavioral assertion", noAnnotation: true},
		{name: "failure against another assertion", wrongAssertion: true},
		{name: "assertion changed during read", changedAnnotation: true},
		{name: "bot review isn't human", review: true, botReview: true},
		{name: "setup failure is not code feedback", checkChange: "startup_failure"},
		{name: "superseded check", checkChange: "success"},
		{name: "check replaced during read", replaceCheckDuringRead: true},
		{name: "check replaced during draft readback", changeFeedbackDuringReadback: true},
		{name: "App bot does not match", draftChange: `"user":{"id":102,"type":"Bot"}`},
		{name: "publisher correlation removed", corruptFinalDraft: true},
		{name: "head ref moved", moveBranch: true, wantCode: contracts.CodeConflict},
		{name: "head ref temporarily unavailable", refStatus: http.StatusServiceUnavailable, wantCode: contracts.CodeUnknown},
		{name: "head ref rate limited", refStatus: http.StatusTooManyRequests, wantCode: contracts.CodeUnknown},
		{name: "primary quota reports reset", refStatus: http.StatusForbidden, wantCode: contracts.CodeUnknown,
			rateHeaders: http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {fmt.Sprint(observedTime.Add(30 * time.Minute).Unix())}},
			wantRetryAt: observedTime.Add(30 * time.Minute)},
		{name: "secondary quota reports retry seconds", refStatus: http.StatusTooManyRequests, wantCode: contracts.CodeUnknown,
			rateHeaders: http.Header{"Retry-After": {"60"}}, wantRetryAt: observedTime.Add(time.Minute)},
		{name: "denied read has no quota reset", refStatus: http.StatusForbidden, wantCode: contracts.CodeUnknown},
		{name: "head ref not observed anonymously", refStatus: http.StatusNotFound, wantCode: contracts.CodeUnknown},
		{name: "review dismissed", review: true, reviewChange: "DISMISSED"},
		{name: "review dismissed during draft readback", review: true, changeFeedbackDuringReadback: true},
		{name: "base moved during final feedback", review: true, moveBaseDuringFinalFeedback: true},
		{name: "head moved during final feedback", moveHeadDuringFinalFeedback: true},
		{name: "draft closed during final feedback", review: true, closeDraftDuringFinalFeedback: true},
		{name: "base moved during final repository read", review: true, moveBaseDuringFinalRepositoryRead: true},
		{name: "draft moved outside original publication approval", draftChange: `"created_at":"` + expiresAt.Add(time.Second).Format(time.RFC3339) + `"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, repositoryReads, reviewReads, mergeChecks, annotationReads, apiCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				apiCalls.Add(1)
				if r.Method != "GET" || r.Header.Get("Authorization") != "" {
					t.Errorf("unexpected external operation %s", r.Method)
				}
				switch r.URL.Path {
				case testRepo:
					repositoryReads.Add(1)
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example"}`)
				case testRepo + "/pulls/3":
					readNumber := reads.Add(1)
					reply := draft
					switch {
					case strings.HasPrefix(tc.draftChange, `"user"`):
						reply = strings.Replace(reply, `"user":{"id":101,"type":"Bot"}`, tc.draftChange, 1)
					case strings.HasPrefix(tc.draftChange, `"created_at"`):
						reply = strings.Replace(reply, `"created_at":"`+created.Format(time.RFC3339)+`"`, tc.draftChange, 1)
					case tc.corruptFinalDraft && readNumber == 2:
						reply = strings.Replace(reply, marker, "different", 1)
					case tc.closeDraftDuringFinalFeedback && reviewReads.Load() == 2:
						reply = strings.Replace(reply, `"state":"open"`, `"state":"closed"`, 1)
					}
					fmt.Fprint(w, reply)
				case testRepo + "/git/ref/heads/main":
					sha := baseSHA
					if tc.moveBaseDuringFinalFeedback && reviewReads.Load() == 2 ||
						tc.moveBaseDuringFinalRepositoryRead && repositoryReads.Load() == 2 {
						sha = newSHA
					}
					fmt.Fprint(w, wireRef("main", sha))
				case testRepo + "/git/ref/heads/" + target.HeadBranch:
					if tc.refStatus != 0 {
						for key, values := range tc.rateHeaders {
							w.Header()[key] = values
						}
						w.WriteHeader(tc.refStatus)
						return
					}
					sha := headSHA
					if tc.moveBranch || (tc.moveHeadDuringFinalFeedback && annotationReads.Load() == 2) {
						sha = newSHA
					}
					fmt.Fprint(w, wireRef(target.HeadBranch, sha))
				case testRepo + "/pulls/3/reviews":
					readNumber := reviewReads.Add(1)
					state := "CHANGES_REQUESTED"
					if tc.reviewChange != "" {
						state = tc.reviewChange
					}
					if tc.changeFeedbackDuringReadback && reads.Load() >= 2 {
						state = "DISMISSED"
					}
					reviewerType := "User"
					if tc.botReview {
						reviewerType = "Bot"
					}
					body := reviewBody
					if tc.changedReviewBody && readNumber == 2 {
						body = "Inspect negative input."
					}
					var bodyField string
					if !tc.missingReviewBody {
						bodyField = fmt.Sprintf(`,"body":%q`, body)
					}
					fmt.Fprintf(w, `[{"id":66,"state":%q,"commit_id":%q,"submitted_at":%q,"pull_request_url":%q,"user":{"id":73,"type":%q}%s}]`,
						state, headSHA, observedTime.Add(-time.Second).Format(time.RFC3339), "http://"+r.Host+testRepo+"/pulls/3", reviewerType, bodyField)
				case mergeCommitPath:
					parent := baseSHA
					if tc.staleMergeBase {
						parent = stagedBaseTree
					}
					fmt.Fprintf(w, `{"sha":%q,"tree":{"sha":%q},"parents":[{"sha":%q},{"sha":%q}]}`, newSHA, stagedHeadTree, parent, headSHA)
				case testRepo + "/commits/" + headSHA + "/check-suites", testRepo + "/commits/" + newSHA + "/check-suites":
					fmt.Fprint(w, `{"total_count":1}`)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					if tc.otherHeadCheck == "" {
						fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
						return
					}
					checkID, completed := uint64(65), created.Add(-time.Second)
					if tc.otherHeadCheck == "selected pre-draft" {
						checkID = 66
					}
					if tc.otherHeadCheck != "pre-draft" && tc.otherHeadCheck != "selected pre-draft" {
						completed = created.Add(time.Second)
					}
					association := pr
					switch tc.otherHeadCheck {
					case "foreign":
						association = foreign
					case "unbound":
						association = ""
					case "partially matching":
						association = strings.Replace(foreign, `"id":51`, `"id":48`, 1)
					case "multiple":
						association = foreign + "," + pr
					}
					check := wireCheck(checkID, dedicated.AppID, "completed", "failure", fmt.Sprintf("%q", completed.Format(time.RFC3339)), association)
					fmt.Fprintf(w, `{"total_count":1,"check_runs":[%s]}`, strings.ReplaceAll(check, "review / build", dedicated.Name))
				case testRepo + "/check-runs/66/annotations":
					annotationNumber := annotationReads.Add(1)
					if tc.noAnnotation {
						fmt.Fprint(w, `[]`)
						return
					}
					title := dedicated.AnnotationTitle
					if tc.wrongAssertion || (tc.changedAnnotation && annotationNumber == 2) {
						title = "different failure"
					}
					if tc.fullAnnotationPage {
						writeRepairAnnotationFixture(w, pageSize, title, true)
						return
					}
					fmt.Fprintf(w, `[{"path":"minutes.py","start_line":1,"end_line":1,"annotation_level":"failure","title":%q,"message":"external prose"}]`, title)
				case checkPath:
					checkNumber := mergeChecks.Add(1)
					if tc.otherHeadCheck == "selected pre-draft" {
						fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
						return
					}
					check := mergedCheck
					if tc.selectedMultiple {
						check = strings.Replace(check, pr, pr+","+foreign, 1)
					}
					if tc.checkChange != "" {
						check = strings.Replace(check, `"failure"`, fmt.Sprintf("%q", tc.checkChange), 1)
					}
					if tc.replaceCheckDuringRead && checkNumber == 2 ||
						tc.changeFeedbackDuringReadback && reads.Load() >= 2 {
						check = strings.Replace(check, `"id":66`, `"id":67`, 1)
					}
					if tc.fullAnnotationPage {
						check = strings.TrimSuffix(check, "}") + fmt.Sprintf(`,"output":{"annotations_count":%d}}`, pageSize)
					}
					fmt.Fprintf(w, `{"total_count":1,"check_runs":[%s]}`, check)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			kind := contracts.DraftRepairCheckFailure
			if tc.review {
				kind = contracts.DraftRepairChangesRequested
			}
			reviewed := dedicated
			if tc.wrongApp {
				reviewed.AppID = fixtureCheckAppID
			}
			if tc.wrongCheck {
				reviewed.Name = "different check"
			}
			selected := &reviewed
			if tc.noPin {
				selected = nil
			}
			proof, err := observeRepairFeedback(t.Context(), e, intent, ids, kind, 66, pin, approvedAt, expiresAt, "minutes.py", selected, server.Client(), server.URL, func() time.Time { return observedTime })
			if (tc.noPin && !tc.review || tc.wrongApp) && apiCalls.Load() != 0 {
				t.Fatalf("repair with absent or forbidden pin performed %d GitHub reads", apiCalls.Load())
			}
			if tc.changeFeedbackDuringReadback && reads.Load() < 2 {
				t.Fatalf("feedback must be checked across draft readback, got %d draft reads", reads.Load())
			}
			if (tc.moveBaseDuringFinalFeedback || tc.closeDraftDuringFinalFeedback) && reviewReads.Load() != 2 ||
				tc.moveHeadDuringFinalFeedback && annotationReads.Load() != 2 ||
				tc.moveBaseDuringFinalRepositoryRead && repositoryReads.Load() != 2 {
				t.Fatal("fixture did not reach the final feedback read")
			}
			if !tc.wantOK {
				if err == nil || proof != (contracts.DraftRepairFeedback{}) {
					t.Fatalf("uncorroborated feedback authorized: %+v, %v", proof, err)
				}
				var rejection *contracts.Error
				if tc.wantCode != "" && (!errors.As(err, &rejection) || rejection.Code != tc.wantCode) {
					t.Fatalf("feedback ended with %v, want %s", err, tc.wantCode)
				}
				var limited *contracts.DraftRepairReadLimitError
				if !tc.wantRetryAt.IsZero() && (!errors.As(err, &limited) || !limited.RetryAt.Equal(tc.wantRetryAt)) {
					t.Fatalf("feedback returned %v, want retry timestamp %v", err, tc.wantRetryAt)
				}
				if tc.refStatus == http.StatusForbidden && tc.rateHeaders == nil && errors.As(err, &limited) {
					t.Fatalf("ordinary denial was reported as rate limiting: %v", err)
				}
				return
			}
			if err != nil || proof.PublicationSHA256 != pin || proof.EvidenceID != "66" || proof.HeadRevision != headSHA || proof.Kind != kind ||
				!contracts.IsDigest(proof.EvidenceSHA256) {
				t.Fatalf("exact feedback refused: %+v, %v", proof, err)
			}
			if tc.name == "generated merge check" && apiCalls.Load() != 21 {
				t.Fatalf("one-page merge check used %d anonymous requests, want 21", apiCalls.Load())
			}
			if tc.review && proof.ReviewBodySHA256 != contracts.SHA256([]byte(reviewBody)) ||
				!tc.review && proof.ReviewBodySHA256 != "" {
				t.Fatalf("unexpected review-body digest: %+v", proof)
			}
		})
	}
}

func TestRepairAnnotationFinalPageRequiresCompleteInventory(t *testing.T) {
	const title = "Reviewed boundary"
	for _, tc := range []struct {
		name  string
		count int
		want  bool
	}{
		{"two full pages", 2 * pageSize, true},
		{"reported count indicates a missing third page", 2*pageSize + 1, false},
		{"reported count disagrees with page contents", 2*pageSize - 1, false},
		{"no count to corroborate a full final page", -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				first := r.URL.Query().Get("page") == "1"
				if first {
					w.Header().Set("Link", `<https://api.github.com/next>; rel="next"`)
				} else {
					w.Header().Set("Link", `<https://api.github.com/previous>; rel="prev"`)
				}
				writeRepairAnnotationFixture(w, pageSize, title, first)
			}))
			defer server.Close()
			requests := probe{client: server.Client(), origin: server.URL}
			digest, err := readRepairAnnotations(t.Context(), &requests, testRepo, 66, "minutes.py", title, tc.count)
			if (err == nil && contracts.IsDigest(digest)) != tc.want || calls.Load() != 2 {
				t.Fatalf("unexpected inventory outcome: digest=%s error=%v requests=%d", digest, err, calls.Load())
			}
		})
	}
}

func writeRepairAnnotationFixture(w http.ResponseWriter, count int, title string, matched bool) {
	rows := make([]repairAnnotation, count)
	for i := range rows {
		rows[i] = repairAnnotation{Path: "fixture.py", StartLine: i + 1, EndLine: i + 1, Level: "notice", Title: "Fixture note"}
	}
	if matched {
		rows[0] = repairAnnotation{Path: "minutes.py", StartLine: 1, EndLine: 1, Level: "failure", Title: title}
	}
	_ = json.NewEncoder(w).Encode(rows)
}
