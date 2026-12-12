package github

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

var reviewLink = regexp.MustCompile(`^\s*<[^<>,\s]+>\s*;\s*rel="(next|prev|first|last)"\s*$`)

// Reviews reports the public history for the enrolled draft independently of
// GitHub's effective merge and required-review decisions.
type Reviews struct {
	State  string   `json:"state"`
	Reason string   `json:"reason"`
	Pages  int      `json:"pages"`
	Exact  []Review `json:"exact,omitempty"`
}

type Review struct {
	ID          uint64    `json:"id,string"`
	ReviewerID  uint64    `json:"reviewer_id,string"`
	State       string    `json:"state"`
	CommitSHA   string    `json:"commit_sha"`
	SubmittedAt time.Time `json:"submitted_at"`
	BodySHA256  string    `json:"body_sha256,omitempty"`
}

type reviewResponse struct {
	ID          uint64     `json:"id"`
	State       string     `json:"state"`
	Commit      string     `json:"commit_id"`
	PullURL     string     `json:"pull_request_url"`
	SubmittedAt *time.Time `json:"submitted_at"`
	Body        *string    `json:"body"`
	User        struct {
		ID   uint64 `json:"id"`
		Type string `json:"type"`
	} `json:"user"`
}

func readReviews(ctx context.Context, p *probe, prPath, candidate string, now func() time.Time) Reviews {
	inventory, pages, why := stableReviewInventory(ctx, p, prPath, now)
	if why != "" {
		return Reviews{State: "unconfirmed", Reason: why, Pages: pages}
	}
	out := summarizeReviews(inventory, candidate)
	out.Pages = pages
	return out
}

func stableReviewInventory(ctx context.Context, p *probe, path string, now func() time.Time) ([]Review, int, string) {
	first, pages, why := reviewInventory(ctx, p, path, now)
	if why != "" {
		return nil, pages, why
	}
	second, repeatedPages, why := reviewInventory(ctx, p, path, now)
	pages += repeatedPages
	if why != "" {
		return nil, pages, why
	}
	if !slices.Equal(first, second) {
		return nil, pages, "review_inventory_changed"
	}
	return second, pages, ""
}

func reviewInventory(ctx context.Context, p *probe, prPath string, now func() time.Time) ([]Review, int, string) {
	query := url.Values{"per_page": {strconv.Itoa(pageSize)}}
	seen := make(map[uint64]bool)
	var reviews []Review
	var lastSubmitted time.Time
	for page := 1; page <= maxPages; page++ {
		query.Set("page", strconv.Itoa(page))
		var response []reviewResponse
		header, why := p.get(ctx, prPath+"/reviews?"+query.Encode(), &response)
		if why != "" {
			return nil, page, why
		}
		if response == nil || len(response) > pageSize {
			return nil, page, "incomplete_review_inventory"
		}
		for _, r := range response {
			if r.ID == 0 || seen[r.ID] {
				return nil, page, "inconsistent_review_pages"
			}
			seen[r.ID] = true
			if r.State == "PENDING" {
				if r.SubmittedAt != nil {
					return nil, page, "inconsistent_review_submission"
				}
				continue
			}
			switch r.State {
			case "COMMENTED", "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			default:
				return nil, page, "unsupported_review_state"
			}
			if !strings.EqualFold(r.PullURL, p.origin+prPath) || !revision.MatchString(r.Commit) ||
				r.SubmittedAt == nil || r.SubmittedAt.IsZero() || r.SubmittedAt.After(now()) ||
				r.SubmittedAt.Before(lastSubmitted) || r.User.ID == 0 {
				return nil, page, "review_attribution_unconfirmed"
			}
			lastSubmitted = r.SubmittedAt.UTC()
			if r.User.Type == "Bot" {
				continue
			}
			if r.User.Type != "User" {
				return nil, page, "reviewer_identity_unconfirmed"
			}
			review := Review{ID: r.ID, ReviewerID: r.User.ID, State: r.State, CommitSHA: r.Commit, SubmittedAt: lastSubmitted}
			if r.Body != nil && r.State == "CHANGES_REQUESTED" {
				review.BodySHA256 = contracts.SHA256([]byte(*r.Body))
			}
			reviews = append(reviews, review)
		}
		more, confirmed := reviewContinuation(header.Values("Link"))
		if !confirmed || (!more && len(response) == pageSize) {
			return nil, page, "review_pagination_unconfirmed"
		}
		if !more {
			if page > 1 && len(response) == 0 {
				return nil, page, "inconsistent_review_pages"
			}
			return reviews, page, ""
		}
		if len(response) != pageSize {
			return nil, page, "inconsistent_review_pages"
		}
	}
	return nil, maxPages, "review_pagination_limit"
}

// Interpret GitHub's pagination metadata without following response URLs.
// Unsupported or malformed relations cannot establish a complete inventory.
func reviewContinuation(headers []string) (more, confirmed bool) {
	rels := make(map[string]bool)
	for _, header := range headers {
		for link := range strings.SplitSeq(header, ",") {
			parts := reviewLink.FindStringSubmatch(link)
			if len(parts) != 2 || rels[parts[1]] {
				return false, false
			}
			rels[parts[1]] = true
		}
	}
	return rels["next"], rels["next"] || !rels["last"]
}

func summarizeReviews(reviews []Review, candidate string) Reviews {
	type disposition struct {
		review Review
		tied   bool
	}
	latest := make(map[uint64]disposition)
	var out Reviews
	comments := false
	for _, review := range reviews {
		if review.State == "COMMENTED" {
			if review.CommitSHA == candidate {
				out.Exact = append(out.Exact, review)
				comments = true
			}
			continue
		}
		prior := latest[review.ReviewerID]
		// The API orders submitted reviews chronologically. Its timestamp
		// cannot establish precedence for two decisions in the same second.
		latest[review.ReviewerID] = disposition{
			review: review, tied: review.SubmittedAt.Equal(prior.review.SubmittedAt),
		}
	}

	var approved, requested, dismissed, otherRevision bool
	for _, d := range latest {
		if d.tied {
			return Reviews{State: "unconfirmed", Reason: "review_order_unconfirmed"}
		}
		r := d.review
		if r.CommitSHA != candidate {
			otherRevision = true
			continue
		}
		out.Exact = append(out.Exact, r)
		switch r.State {
		case "APPROVED":
			approved = true
		case "CHANGES_REQUESTED":
			requested = true
		case "DISMISSED":
			dismissed = true
		}
	}
	slices.SortFunc(out.Exact, func(a, b Review) int {
		if order := a.SubmittedAt.Compare(b.SubmittedAt); order != 0 {
			return order
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	switch {
	case approved && requested:
		out.State, out.Reason = "conflicting_reviews", "different_exact_reviewer_dispositions"
	case requested:
		out.State, out.Reason = "changes_requested", "exact_changes_request_observed"
	case approved:
		out.State, out.Reason = "approval_observed", "exact_approval_observed"
	case dismissed:
		out.State, out.Reason = "dismissed", "exact_review_dismissed"
	case otherRevision:
		out.State, out.Reason = "outdated", "dispositions_for_other_revisions"
	case comments:
		out.State, out.Reason = "comments_only", "exact_review_comments_observed"
	default:
		out.State, out.Reason = "no_exact_review", "no_submitted_exact_user_review"
	}
	return out
}
