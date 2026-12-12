package main

import (
	"context"
	"errors"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/reviewevidence"
)

func TestOpenDispositionRequiresCurrentPRAndTwoAcceptedReviews(t *testing.T) {
	reviewRefChanged := errors.New("reviewed refs changed")
	for _, tc := range []struct {
		name        string
		reviews     string
		failCheck   int
		calls       int
		wantsVerify bool
		pass        bool
		preview     bool
	}{
		{"repository and both reviews pass", "both_reviews_accepted", 0, 2, true, true, false},
		{"PR already outdated", "both_reviews_accepted", 1, 1, false, false, false},
		{"PR changed during verification", "both_reviews_accepted", 2, 2, true, false, false},
		{"security review on hold", "hold", 0, 1, true, false, false},
		{"preview includes hold", "hold", 0, 2, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, verified := 0, false
			out, err := checkOpenDisposition(t.Context(), !tc.preview, func(context.Context) error {
				calls++
				if calls == tc.failCheck {
					return reviewRefChanged
				}
				return nil
			}, func() (reviewevidence.VerifiedLocalReview, error) {
				verified = true
				return reviewevidence.VerifiedLocalReview{State: tc.reviews}, nil
			}, nil)
			if calls != tc.calls || verified != tc.wantsVerify || (err == nil) != tc.pass ||
				(out.State == tc.reviews) != tc.pass {
				t.Fatalf("gate result: calls=%d verified=%t state=%q err=%v", calls, verified, out.State, err)
			}
			if tc.failCheck != 0 && !errors.Is(err, reviewRefChanged) {
				t.Fatalf("exact PR verification error was lost: %v", err)
			}
		})
	}
}

func TestOpenDispositionChecksIndependentApprovalBeforeFinalRefRead(t *testing.T) {
	missing := errors.New("independent approval missing")
	for _, want := range []error{nil, missing} {
		calls := 0
		verified := false
		got, err := checkOpenDisposition(t.Context(), true, func(context.Context) error {
			calls++
			return nil
		}, func() (reviewevidence.VerifiedLocalReview, error) {
			verified = true
			return reviewevidence.VerifiedLocalReview{State: "both_reviews_accepted"}, nil
		}, func(context.Context) error {
			if calls != 1 || !verified {
				t.Fatal("human approval read must run before the final ref check")
			}
			return want
		})
		if !errors.Is(err, want) || (got.State != "") != (want == nil) || (calls == 2) != (want == nil) {
			t.Fatalf("unexpected approval gate result: %v %v %d", got, err, calls)
		}
	}
}
