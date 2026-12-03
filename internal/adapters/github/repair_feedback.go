package github

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// RepairCodeCheck pins a dedicated CI publisher and a specific failure
// annotation emitted by the reviewed behavioral check.
type RepairCodeCheck struct {
	AppID           uint64 `json:"app_id,string"`
	Name            string `json:"name"`
	AnnotationTitle string `json:"annotation_title"`
}

func (p RepairCodeCheck) Validate() error {
	validText := func(text string) bool {
		return text != "" && len(text) <= 256 && strings.TrimSpace(text) == text &&
			!strings.ContainsFunc(text, unicode.IsControl)
	}
	if p.AppID == 0 || p.AppID == fixtureCheckAppID || p.Name == fixtureDraftCheck ||
		!validText(p.Name) || !validText(p.AnnotationTitle) {
		return contracts.Reject(contracts.CodeInvalid, "repair code feedback requires a dedicated CI App, check name and failure annotation title")
	}
	return nil
}

// ObserveRepairFeedback proves the installed publisher's exact open draft and
// the owner's selected current feedback. Only GitHub identifiers and digest
// metadata are returned. The draft and review prose never leave this adapter.
func ObserveRepairFeedback(ctx context.Context, e contracts.Enrollment, intent DraftIntent, ids DraftIDs,
	kind string, evidenceID uint64, publicationSHA256 string, approvedAt, expiresAt time.Time, file string, codeCheck *RepairCodeCheck) (contracts.DraftRepairFeedback, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeRepairFeedback(ctx, e, intent, ids, kind, evidenceID, publicationSHA256, approvedAt, expiresAt, file, codeCheck,
		client, apiOrigin, time.Now)
}

func observeRepairFeedback(ctx context.Context, e contracts.Enrollment, intent DraftIntent, ids DraftIDs,
	kind string, evidenceID uint64, publicationSHA256 string, approvedAt, expiresAt time.Time, file string, codeCheck *RepairCodeCheck,
	client *http.Client, origin string, now func() time.Time) (_ contracts.DraftRepairFeedback, failure error) {
	var empty contracts.DraftRepairFeedback
	t := intent.Target
	if err := validateFixturePublicationTarget(e, t); err != nil {
		return empty, err
	}
	if intent.SchemaVersion != contracts.Version || intent.AppBotID == 0 || !contracts.IsDigest(intent.Marker) ||
		ids.ID == 0 || ids.Number == 0 || evidenceID == 0 || !contracts.IsDigest(publicationSHA256) ||
		approvedAt.IsZero() || !expiresAt.After(approvedAt) ||
		(kind != contracts.DraftRepairCheckFailure && kind != contracts.DraftRepairChangesRequested) {
		return empty, contracts.Reject(contracts.CodeInvalid, "post-draft feedback requires a reviewed draft and exact feedback ID")
	}
	if err := e.Validate(now().UTC()); err != nil {
		return empty, err
	}
	if kind == contracts.DraftRepairCheckFailure {
		if codeCheck == nil || !contracts.ValidProposalPath(file) {
			return empty, contracts.Reject(contracts.CodeConflict, "original draft approval has no reviewed behavioral code check")
		}
		if err := codeCheck.Validate(); err != nil {
			return empty, err
		}
		t.CheckName, t.CheckAppID = codeCheck.Name, codeCheck.AppID
	}
	t.DraftID, t.DraftNumber = ids.ID, ids.Number
	// The immutable publication deadline bounds creation. The current read
	// has its own time limit and may occur well after the original approval.
	window := min(timeout, e.ExpiresAt.Sub(now()))
	t.Deadline = now().UTC().Add(window)
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	requests := probe{client: client, origin: origin}
	defer func() {
		if failure != nil && requests.rateLimit != nil {
			limit := &contracts.DraftRepairReadLimitError{RetryAt: repairReadRetryTime(requests.rateLimit, now())}
			failure = contracts.WithCause(contracts.CodeUnknown, limit.Error(), limit)
		}
	}()
	root := "/repos/" + t.Owner + "/" + t.Repository
	prPath := root + "/pulls/" + strconv.FormatUint(ids.Number, 10)
	if err := verifyRepairRepository(ctx, &requests, root, t); err != nil {
		return empty, err
	}
	read := func() (repairPull, error) {
		var pr repairPull
		if _, why := requests.get(ctx, prPath, &pr); why != "" {
			return pr, contracts.Reject(contracts.CodeUnknown, "the published draft could not be read")
		}
		if pr.State != "open" || pr.Draft == nil || !*pr.Draft || pr.Merged == nil || *pr.Merged ||
			t.matchPull(pr.pull, false) != "" || pr.User.ID != intent.AppBotID || pr.User.Type != "Bot" ||
			!hasDraftMarker(pr.Body, intent.Marker) {
			return pr, contracts.Reject(contracts.CodeConflict, "the published draft no longer matches the verified handoff")
		}
		if pr.CreatedAt.IsZero() || pr.CreatedAt.Before(approvedAt.Truncate(time.Second)) ||
			pr.CreatedAt.After(expiresAt) || pr.CreatedAt.After(intent.Target.Deadline) || pr.CreatedAt.After(now()) {
			return pr, contracts.Reject(contracts.CodeConflict, "draft creation is outside the original publication window")
		}
		return pr, nil
	}
	pr, err := read()
	if err != nil {
		return empty, err
	}
	type feedbackRead struct {
		digest, reviewBodySHA256 string
		reviews                  []Review
	}
	readFeedback := func() (feedbackRead, error) {
		if kind == contracts.DraftRepairCheckFailure {
			proof, err := readRepairCheckFailure(ctx, &requests, root, t, pr, evidenceID, file, codeCheck.AnnotationTitle, now)
			if err != nil {
				return feedbackRead{}, err
			}
			digest, err := contracts.Digest(proof)
			return feedbackRead{digest: digest}, err
		}
		reviews, _, why := reviewInventory(ctx, &requests, prPath, now)
		if why != "" {
			return feedbackRead{}, contracts.Reject(contracts.CodeUnknown, "draft review inventory could not be corroborated")
		}
		selected, err := exactRepairReview(summarizeReviews(reviews, t.HeadSHA), evidenceID, pr.CreatedAt)
		if err != nil {
			return feedbackRead{}, err
		}
		digest, err := contracts.Digest(selected)
		return feedbackRead{digest: digest, reviewBodySHA256: selected.BodySHA256, reviews: reviews}, err
	}
	initial, err := readFeedback()
	if err != nil {
		return empty, err
	}
	verifyTarget := func() error {
		for _, ref := range []struct{ name, revision string }{{t.BaseBranch, t.BaseSHA}, {t.HeadBranch, t.HeadSHA}} {
			switch readDraftBranch(ctx, &requests, root, ref.name, ref.revision).State {
			case "matches_intent":
			case "differs_from_intent":
				return contracts.Reject(contracts.CodeConflict, "published draft branch moved")
			default:
				return contracts.Reject(contracts.CodeUnknown, "published draft branch could not be corroborated")
			}
		}
		latest, err := read()
		if err != nil {
			return err
		}
		if !latest.CreatedAt.Equal(pr.CreatedAt) || (kind == contracts.DraftRepairCheckFailure && latest.MergeCommitSHA != pr.MergeCommitSHA) {
			return contracts.Reject(contracts.CodeConflict, "published draft changed while checking feedback")
		}
		return nil
	}
	if err := verifyTarget(); err != nil {
		return empty, err
	}
	// Corroborate the selected feedback and target on both sides of the
	// intervening reads. GitHub exposes these through separate endpoints.
	confirmed, err := readFeedback()
	if err != nil {
		return empty, err
	}
	if initial.digest != confirmed.digest || !slices.Equal(initial.reviews, confirmed.reviews) {
		return empty, contracts.Reject(contracts.CodeConflict, "draft feedback changed during readback")
	}
	if err := verifyRepairRepository(ctx, &requests, root, t); err != nil {
		return empty, err
	}
	if err := verifyTarget(); err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return contracts.DraftRepairFeedback{
		RepositoryID: strconv.FormatUint(t.RepositoryID, 10), PullRequestID: strconv.FormatUint(ids.ID, 10),
		PullRequestNumber: strconv.FormatUint(ids.Number, 10), EvidenceID: strconv.FormatUint(evidenceID, 10),
		Kind: kind, HeadRevision: t.HeadSHA, BaseRevision: t.BaseSHA, EvidenceSHA256: confirmed.digest, PublicationSHA256: publicationSHA256,
		ReviewBodySHA256: confirmed.reviewBodySHA256,
	}, nil
}

func repairReadRetryTime(header http.Header, now time.Time) time.Time {
	var retry time.Time
	if header.Get("X-RateLimit-Remaining") == "0" {
		if seconds, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil && seconds > 0 && seconds <= now.Add(24*time.Hour).Unix() {
			retry = time.Unix(seconds, 0).UTC()
		}
	}
	var after time.Time
	value := header.Get("Retry-After")
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil && seconds <= 86_400 {
		after = now.Add(time.Duration(seconds) * time.Second)
	} else if instant, err := http.ParseTime(value); err == nil && instant.Before(now.Add(24*time.Hour)) {
		after = instant
	}
	if after.After(retry) {
		retry = after
	}
	if !retry.After(now) {
		return time.Time{}
	}
	return retry.UTC()
}

type repairPull struct {
	reconciledPull
	CreatedAt      time.Time `json:"created_at"`
	MergeCommitSHA string    `json:"merge_commit_sha"`
}

func verifyRepairRepository(ctx context.Context, requests *probe, root string, t Target) error {
	if state, reason := checkDraftRepository(ctx, requests, root, t); reason != "" {
		code := contracts.CodeUnknown
		if state == "blocked" {
			code = contracts.CodeConflict
		}
		return contracts.Reject(code, "the publication repository could not be corroborated")
	}
	return nil
}

func exactRepairReview(reviews Reviews, evidenceID uint64, createdAt time.Time) (Review, error) {
	if reviews.State == "changes_requested" {
		for _, r := range reviews.Exact {
			if r.ID == evidenceID && r.State == "CHANGES_REQUESTED" && contracts.IsDigest(r.BodySHA256) &&
				!r.SubmittedAt.Before(createdAt) {
				return r, nil
			}
		}
	}
	return Review{}, contracts.Reject(contracts.CodeConflict, "selected review is not a current exact change request")
}

type failedCodeCheck struct {
	Check             Check  `json:"check"`
	AnnotationsSHA256 string `json:"annotations_sha256"`
}

func readRepairCheckFailure(ctx context.Context, requests *probe, root string, t Target, pr repairPull, evidenceID uint64,
	file, title string, now func() time.Time) (failedCodeCheck, error) {
	var empty failedCodeCheck
	heads := []string{t.HeadSHA}
	if pr.MergeCommitSHA != "" && pr.MergeCommitSHA != t.HeadSHA {
		if !revision.MatchString(pr.MergeCommitSHA) || len(pr.MergeCommitSHA) != len(t.HeadSHA) || pr.MergeCommitSHA == t.BaseSHA {
			return empty, contracts.Reject(contracts.CodeConflict, "draft merge revision could not be corroborated")
		}
		heads = append(heads, pr.MergeCommitSHA)
	}
	var found *Check
	annotationCount := -1
	for _, sha := range heads {
		candidates, _, _, why := readChecksAt(ctx, requests, root, t, sha)
		if why != "" {
			return empty, contracts.Reject(contracts.CodeUnknown, "draft check inventory could not be corroborated")
		}
		for _, run := range candidates {
			// GitHub can report the same check on both commit endpoints.
			if run.HeadSHA != t.HeadSHA && (pr.MergeCommitSHA == "" || run.HeadSHA != pr.MergeCommitSHA) {
				return empty, contracts.Reject(contracts.CodeConflict, "draft check revision differs from the reviewed pull request")
			}
			// A completed run from before draft creation cannot compete with the
			// selected feedback. A stale selection or unfinished run still blocks.
			if run.ID != evidenceID && run.Status == "completed" && run.CompletedAt != nil &&
				!run.CompletedAt.IsZero() && run.CompletedAt.Before(pr.CreatedAt) {
				continue
			}
			if run.ID != evidenceID && checkBelongsToOtherDraft(t, run.PullRequests) {
				continue
			}
			check, state, _ := evaluateCheckAt(t, run, run.HeadSHA, now())
			if run.ID != evidenceID || len(run.PullRequests) != 1 || check == nil || state != "check_failed" || check.Conclusion != "failure" ||
				check.CompletedAt == nil || check.CompletedAt.Before(pr.CreatedAt) {
				return empty, contracts.Reject(contracts.CodeConflict, "selected check is not the sole current code check failure")
			}
			count := -1
			if run.Output.AnnotationsCount != nil {
				count = *run.Output.AnnotationsCount
				if count < 0 || count > maxPages*pageSize {
					return empty, contracts.Reject(contracts.CodeUnknown, "behavioral check annotation count is outside the observation limit")
				}
			}
			if found != nil && (!sameFailedCheck(*found, *check) || count != annotationCount) {
				return empty, contracts.Reject(contracts.CodeConflict, "draft check inventory differs across the pinned revisions")
			}
			found, annotationCount = check, count
		}
	}
	if found == nil {
		return empty, contracts.Reject(contracts.CodeConflict, "the selected failed check was not observed")
	}
	if found.HeadSHA != t.HeadSHA {
		merge, err := readStagedCommit(ctx, requests, root, found.HeadSHA)
		if err != nil {
			return empty, err
		}
		if len(merge.Parents) != 2 || merge.Parents[0].SHA != t.BaseSHA || merge.Parents[1].SHA != t.HeadSHA {
			return empty, contracts.Reject(contracts.CodeConflict, "draft test merge does not have the reviewed base and head as parents")
		}
	}
	annotations, err := readRepairAnnotations(ctx, requests, root, evidenceID, file, title, annotationCount)
	if err != nil {
		return empty, err
	}
	completedAt := found.CompletedAt.UTC()
	found.CompletedAt = &completedAt
	return failedCodeCheck{Check: *found, AnnotationsSHA256: annotations}, nil
}

func checkBelongsToOtherDraft(t Target, pulls []pull) bool {
	if len(pulls) != 1 {
		return false
	}
	pr := pulls[0]
	// Pull request numbers identify a draft only within the base repository.
	// Require two different identifiers and a complete ref association there.
	return pr.ID != 0 && pr.ID != t.DraftID && pr.Number != 0 && pr.Number != t.DraftNumber &&
		pr.Base.Repo.ID == t.RepositoryID && pr.Head.Repo.ID != 0 && pr.Head.SHA == t.HeadSHA &&
		validRef(pr.Base.Ref) && validRef(pr.Head.Ref) && len(pr.Base.SHA) == len(t.BaseSHA) && revision.MatchString(pr.Base.SHA)
}

func sameFailedCheck(a, b Check) bool {
	return a.ID == b.ID && a.Name == b.Name && a.AppID == b.AppID && a.HeadSHA == b.HeadSHA &&
		a.Conclusion == b.Conclusion && a.Status == b.Status && a.CompletedAt.Equal(*b.CompletedAt)
}

type repairAnnotation struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Level     string `json:"annotation_level"`
	Title     string `json:"title"`
}

func readRepairAnnotations(ctx context.Context, requests *probe, root string, id uint64, file, title string, expectedCount int) (string, error) {
	route := root + "/check-runs/" + strconv.FormatUint(id, 10) + "/annotations?"
	query := url.Values{"per_page": {strconv.Itoa(pageSize)}}
	var annotations []repairAnnotation
	matched := 0
	for page := 1; page <= maxPages; page++ {
		query.Set("page", strconv.Itoa(page))
		var current []repairAnnotation
		headers, why := requests.get(ctx, route+query.Encode(), &current)
		if why != "" || current == nil || len(current) > pageSize {
			return "", contracts.Reject(contracts.CodeUnknown, "behavioral check annotation inventory is unavailable")
		}
		more, complete := reviewContinuation(headers.Values("Link"))
		count := len(annotations) + len(current)
		if !complete || (more && len(current) != pageSize) || (!more && len(current) == pageSize && expectedCount < 0) ||
			(expectedCount >= 0 && (count > expectedCount || more != (count < expectedCount))) ||
			(page > 1 && len(current) == 0) {
			return "", contracts.Reject(contracts.CodeUnknown, "behavioral check annotation inventory is incomplete")
		}
		for _, a := range current {
			if a.Path == file && a.Title == title && a.Level == "failure" {
				if a.StartLine < 1 || a.EndLine < a.StartLine {
					return "", contracts.Reject(contracts.CodeConflict, "behavioral failure annotation has no valid source location")
				}
				matched++
			}
		}
		annotations = append(annotations, current...)
		if !more {
			if matched != 1 {
				return "", contracts.Reject(contracts.CodeConflict, "the pinned assertion did not report one failure on the enrolled file")
			}
			return contracts.Digest(annotations)
		}
	}
	return "", contracts.Reject(contracts.CodeUnknown, "behavioral check annotation inventory exceeds its page limit")
}
