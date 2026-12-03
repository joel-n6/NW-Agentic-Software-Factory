package github

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func wireReview(id, actor uint64, kind, state, commit string, minute int) string {
	return fmt.Sprintf(`{"id":%d,"user":{"id":%d,"type":%q},"state":%q,"commit_id":%q,
		"pull_request_url":"DRAFT_ORIGIN","submitted_at":"2026-12-02T11:%02d:00Z",
		"body":"fixture content must stay out of the receipt"}`, id, actor, kind, state, commit, minute)
}

func reviewPage(rows ...string) testReply {
	return testReply{body: "[" + strings.Join(rows, ",") + "]"}
}

func repeatedReviews(rows ...string) [][]testReply {
	page := []testReply{reviewPage(rows...)}
	return [][]testReply{page, page}
}

func TestReviewedDraftReportsOnlyAttributedExactDispositions(t *testing.T) {
	e, target := inputs(t)
	const account = 9007199254740997
	approved := wireReview(41, account, "User", "APPROVED", headSHA, 1)
	outdated := wireReview(42, account, "User", "CHANGES_REQUESTED", newSHA, 2)
	requested := wireReview(43, 2, "User", "CHANGES_REQUESTED", headSHA, 3)
	commented := wireReview(44, account, "User", "COMMENTED", headSHA, 4)
	dismissed := wireReview(45, account, "User", "DISMISSED", headSHA, 5)
	superseding := wireReview(46, account, "User", "CHANGES_REQUESTED", headSHA, 6)
	bot := wireReview(47, 3, "Bot", "APPROVED", headSHA, 7)
	pending := `{"id":48,"state":"PENDING","body":"unsubmitted"}`
	tied := wireReview(49, account, "User", "CHANGES_REQUESTED", headSHA, 1)
	for _, tt := range []struct {
		name, state, next string
		rows              []string
		ids               []uint64
	}{
		{"empty", "no_exact_review", "inspect_current_review", nil, nil},
		{"approval", "approval_observed", "inspect_current_review", []string{approved}, []uint64{41}},
		{"older exact disposition superseded", "outdated", "inspect_current_review", []string{approved, outdated}, nil},
		{"comment does not supersede disposition", "approval_observed", "inspect_current_review", []string{approved, commented}, []uint64{41, 44}},
		{"changes", "changes_requested", "inspect_review_changes", []string{requested}, []uint64{43}},
		{"different reviewers disagree", "conflicting_reviews", "inspect_conflicting_reviews", []string{approved, requested}, []uint64{41, 43}},
		{"same reviewer latest decisive review", "changes_requested", "inspect_review_changes", []string{approved, superseding}, []uint64{46}},
		{"dismissal suppresses older review", "dismissed", "inspect_current_review", []string{approved, dismissed}, []uint64{45}},
		{"same timestamp for same reviewer", "unconfirmed", "inspect_current_review", []string{approved, tied}, nil},
		{"automation and pending excluded", "comments_only", "inspect_current_review", []string{commented, bot, pending}, []uint64{44}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scenario := wireScenario{pages: []testReply{{body: checks(1,
				wireCheck(1, 20, "completed", "success", `"2026-12-02T11:59:00Z"`, wirePR()))}},
				reviews: repeatedReviews(tt.rows...)}
			got, err := simulate(t, e, target, scenario, observedTime)
			if err != nil || got.State != "check_succeeded" || got.Reviews == nil || got.Reviews.State != tt.state ||
				got.Reviews.Pages != 2 || got.APIRequests != 9 {
				t.Fatalf("unexpected observations: %+v, reviews %+v, error %v", got, got.Reviews, err)
			}
			var ids []uint64
			for _, review := range got.Reviews.Exact {
				if review.CommitSHA != headSHA || review.SubmittedAt.IsZero() {
					t.Fatalf("unbound review entered result: %+v", review)
				}
				if review.ID == 41 && review.ReviewerID != account {
					t.Fatalf("reviewer ID lost precision: %+v", review)
				}
				ids = append(ids, review.ID)
			}
			if !reflect.DeepEqual(ids, tt.ids) {
				t.Fatalf("exact review IDs = %v, want %v", ids, tt.ids)
			}
			if _, next := feedbackAction(got); next != tt.next {
				t.Fatalf("operator action = %q, want %q", next, tt.next)
			}
		})
	}
}

func TestReviewProbeFailsClosedOnUnstableOrIncompleteEvidence(t *testing.T) {
	e, target := inputs(t)
	approved := wireReview(41, 1, "User", "APPROVED", headSHA, 1)
	dismissed := wireReview(41, 1, "User", "DISMISSED", headSHA, 1)
	var firstPageRows []string
	for id := uint64(100); id < 100+pageSize; id++ {
		firstPageRows = append(firstPageRows, wireReview(id, 3, "Bot", "COMMENTED", headSHA, 0))
	}
	firstPage := reviewPage(firstPageRows...)
	firstPage.next = true
	lastPage := reviewPage(approved)
	lastPage.link = `<https://api.github.com/reviews?page=1>; rel="prev", <https://api.github.com/reviews?page=1>; rel="first"`
	malformed := reviewPage(firstPageRows...)
	malformed.link = `<https://api.github.com/reviews?page=2>; rel=next`
	for _, tt := range []struct {
		name, state, reason string
		reviews             [][]testReply
	}{
		{"stable pages", "approval_observed", "exact_approval_observed",
			[][]testReply{{firstPage, lastPage}, {firstPage, lastPage}}},
		{"unrecognized next relation on full page", "unconfirmed", "review_pagination_unconfirmed",
			[][]testReply{{malformed}}},
		{"full last page remains uncertain", "unconfirmed", "review_pagination_unconfirmed",
			[][]testReply{{reviewPage(firstPageRows...)}}},
		{"changed review during read", "unconfirmed", "review_inventory_changed",
			[][]testReply{{reviewPage(approved)}, {reviewPage(dismissed)}}},
		{"duplicate across pages", "unconfirmed", "inconsistent_review_pages",
			[][]testReply{{firstPage, reviewPage(firstPageRows[0])}}},
		{"short continuation page", "unconfirmed", "inconsistent_review_pages",
			[][]testReply{{{body: "[]", next: true}}}},
		{"more than four pages", "unconfirmed", "review_pagination_limit",
			[][]testReply{{fullBotPage(100), fullBotPage(200), fullBotPage(300), fullBotPage(400)}}},
		{"oversized body", "unconfirmed", "response_unconfirmed", [][]testReply{{{body: strings.Repeat(" ", maxBody+1)}}}},
		{"null data", "unconfirmed", "incomplete_review_inventory", [][]testReply{{{body: "null"}}}},
		{"foreign draft review", "unconfirmed", "review_attribution_unconfirmed",
			[][]testReply{{reviewPage(strings.Replace(approved, "DRAFT_ORIGIN", "https://elsewhere.invalid/pulls/3", 1))}}},
		{"unrecognized account type", "unconfirmed", "reviewer_identity_unconfirmed",
			[][]testReply{{reviewPage(wireReview(41, 1, "Organization", "APPROVED", headSHA, 1))}}},
		{"missing commit", "unconfirmed", "review_attribution_unconfirmed",
			[][]testReply{{reviewPage(wireReview(41, 1, "User", "APPROVED", "", 1))}}},
		{"out-of-order reviews", "unconfirmed", "review_attribution_unconfirmed",
			[][]testReply{{reviewPage(approved, wireReview(42, 1, "User", "CHANGES_REQUESTED", headSHA, 0))}}},
		{"redirect", "unconfirmed", "resource_redirected", [][]testReply{{{code: http.StatusFound}}}},
		{"rate limited", "unconfirmed", "access_or_rate_limit", [][]testReply{{{code: http.StatusTooManyRequests}}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := simulate(t, e, target, wireScenario{
				pages: []testReply{{body: checks(0)}}, reviews: tt.reviews,
			}, observedTime)
			if err != nil || got.State != "missing" || got.Reviews == nil || got.Reviews.State != tt.state ||
				got.Reviews.Reason != tt.reason || (tt.state == "unconfirmed" && len(got.Reviews.Exact) != 0) ||
				got.Reviews.Pages > 2*maxPages || got.APIRequests > 18 {
				t.Fatalf("unexpected observations: %+v, reviews %+v, error %v", got, got.Reviews, err)
			}
		})
	}
}

func fullBotPage(start uint64) testReply {
	var rows []string
	for id := start; id < start+pageSize; id++ {
		rows = append(rows, wireReview(id, 3, "Bot", "COMMENTED", headSHA, 0))
	}
	page := reviewPage(rows...)
	page.next = true
	return page
}

func TestReviewFeedbackRevalidatesDraftAfterReadingReview(t *testing.T) {
	e, target := inputs(t)
	scenario := wireScenario{pages: []testReply{{code: 403}},
		reviews: repeatedReviews(wireReview(41, 1, "User", "APPROVED", headSHA, 1))}
	read := func() Observation {
		t.Helper()
		got, err := simulate(t, e, target, scenario, observedTime)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	stable := read()
	if stable.State != "unconfirmed" || stable.Reason != "access_or_rate_limit" ||
		stable.Reviews == nil || stable.Reviews.State != "approval_observed" {
		t.Fatalf("review inventory should be available when only the check is unavailable: %+v", stable)
	}
	scenario.finalPR = strings.Replace(wirePR(), headSHA, newSHA, 1)
	drift := read()
	if drift.State != "blocked" || drift.Reason != "draft_head_changed" || drift.Reviews != nil {
		t.Fatalf("head change left review evidence attached: %+v", drift)
	}
}
