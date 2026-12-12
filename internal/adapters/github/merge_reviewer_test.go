package github

import (
	"context"
	"net/url"
	"testing"
)

func TestMergeReviewerChecksStablePermissionAndDistinctAccount(t *testing.T) {
	for _, test := range []struct {
		name, expected string
	}{
		{"write", "eligible_account_observed"},
		{"maintain", "eligible_account_observed"},
		{"read", "reviewer_permission_ineligible"},
		{"bot-reviewer", "reviewer_permission_ineligible"},
		{"same-id", "reviewer_is_contributor"},
		{"reassigned-login", "reviewer_account_differs_from_settings"},
		{"moved-account", "reviewer_account_changed_during_readback"},
		{"unexpected-login", "reviewer_account_unconfirmed"},
		{"inaccessible", "reviewer_account_unconfirmed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := MergeOwnerReadback{Reviewer: "fixture-reviewer", Contributor: "fixture-app[bot]"}
			if test.name == "reassigned-login" {
				target.ReviewerID = 702
			}
			calls := 0
			read := func(_ context.Context, path string, out any) bool {
				calls++
				switch path {
				case testRepo + "/collaborators/" + target.Reviewer + "/permission":
					if test.name == "inaccessible" {
						return false
					}
					level, kind, login := "write", "User", target.Reviewer
					switch test.name {
					case "read", "maintain":
						level = test.name
					case "bot-reviewer":
						kind = "Bot"
					case "unexpected-login":
						login = "unexpected"
					}
					*out.(*collaboratorPermission) = collaboratorPermission{Level: level, User: appAccount{ID: 700, Login: login, Type: kind}}
				case "/users/" + url.PathEscape(target.Contributor):
					account := appAccount{ID: 701, Login: target.Contributor, Type: "Bot"}
					if test.name == "same-id" {
						account.ID = 700
					}
					if test.name == "moved-account" && calls == 4 {
						account.ID = 703
					}
					*out.(*appAccount) = account
				default:
					t.Fatalf("unexpected path %s", path)
				}
				return true
			}
			report := observeMergeReviewer(t.Context(), read, testRepo, target)
			if report.State != test.expected {
				t.Fatalf("wanted %s, got %+v", test.expected, report)
			}
			if test.expected == "eligible_account_observed" &&
				(report.ReviewerID != 700 || report.ContributorID != 701 || report.Permission != test.name || calls != 4) {
				t.Fatalf("expected verified distinct identities and readbacks: %+v, calls %d", report, calls)
			}
		})
	}
}

func TestMergeReviewerPairRejectsPartialOrMalformedLogins(t *testing.T) {
	for _, test := range []MergeOwnerReadback{
		{Reviewer: "reviewer"}, {Contributor: "author"},
		{Reviewer: "same", Contributor: "SAME"},
		{Reviewer: "first[bot]", Contributor: "second"},
		{Reviewer: "first", Contributor: "second/third"},
	} {
		if validMergeReviewerPair(test) {
			t.Fatalf("accepted invalid review pair %+v", test)
		}
	}
}
