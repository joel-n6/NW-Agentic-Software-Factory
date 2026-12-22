package providerconfig

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/reviewevidence"
	"golang.org/x/sys/unix"
)

type localReviewRecord struct {
	Raw       []byte `json:"statement_bytes"`
	Signature []byte `json:"signature"`
}

// LocalReviewSummary exposes the decisions without notes, findings, paths,
// evidence hashes, the statement bytes or the signature.
type LocalReviewSummary struct {
	State      string    `json:"state"`
	PullHead   string    `json:"pull_head"`
	Principal  string    `json:"principal"`
	ReviewedAt time.Time `json:"reviewed_at"`
	Code       string    `json:"code"`
	Security   string    `json:"security"`
}

func localReviewName(scope contracts.Scope, repo, pullID uint64, head string) (string, error) {
	key, err := contracts.Digest(struct {
		Scope contracts.Scope `json:"scope"`
		Repo  uint64          `json:"repository_id,string"`
		Pull  uint64          `json:"pull_id,string"`
		Head  string          `json:"head_sha"`
	}{scope, repo, pullID, head})
	return "local-review-" + key + ".json", err
}

func readLocalReview(root *os.Root, name string) (*localReviewRecord, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if !privateFile(file) {
		return nil, ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	var record localReviewRecord
	if err != nil || jsoninput.DecodeBounded(data, &record, maxBytes) != nil {
		return nil, ErrInvalid
	}
	return &record, nil
}

// RetainLocalReview saves a privately verified disposition for operator
// readback. Publication and merge still recheck the original evidence.
func RetainLocalReview(ctx context.Context, path string, review reviewevidence.VerifiedLocalReview, now time.Time) error {
	root, err := openRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return err
	}
	defer lock.Close()
	snapshot, err := load(root)
	if err != nil {
		return err
	}
	statement := review.Statement
	if snapshot.Revision != statement.Settings {
		return ErrConflict
	}
	pull := statement.Input.Pull
	policy, err := snapshot.ReleasePolicy(pull.Scope)
	if err != nil || policy.LocalReviews == nil || policy.GitHub == nil || *policy.GitHub != statement.Repository {
		return ErrDenied
	}
	verified, err := reviewevidence.ReadSignedStatement(*policy.LocalReviews, review.Raw, review.Signature, now)
	if err != nil {
		return err
	}
	// The signed claim contains optional nested receipts. Compare their
	// canonical contents rather than addresses assigned by each decode.
	signedDigest, err := contracts.Digest(verified)
	if err != nil {
		return err
	}
	suppliedDigest, err := contracts.Digest(statement)
	if err != nil || signedDigest != suppliedDigest {
		return ErrConflict
	}
	name, err := localReviewName(pull.Scope, statement.Repository.ID, pull.PullID, pull.Head)
	if err != nil {
		return err
	}
	saved, err := readLocalReview(root, name)
	if err != nil {
		return err
	}
	if saved != nil {
		if bytes.Equal(saved.Raw, review.Raw) && bytes.Equal(saved.Signature, review.Signature) {
			return nil
		}
		// Only the signature decides whether the current authority signed
		// the retained record. A record it signed keeps the ordering rule
		// even if it now fails another check, such as a timestamp ahead of
		// a stale clock in an overlapping retain.
		key, _ := base64.StdEncoding.Strict().DecodeString(policy.LocalReviews.PublicKey)
		if ed25519.Verify(key, saved.Raw, saved.Signature) {
			var previous reviewevidence.LocalReviewStatement
			if json.Unmarshal(saved.Raw, &previous) != nil || previous.ReviewedAt.IsZero() ||
				!previous.ReviewedAt.Before(statement.ReviewedAt) {
				return ErrConflict
			}
		} else if err := supersedeLocalReview(ctx, root, name, *saved); err != nil {
			// The current authority did not sign the retained record, for
			// example after a signer rotation. It is kept for audit under its
			// own name, and the verified disposition takes the slot.
			return err
		}
	}
	raw, err := json.Marshal(localReviewRecord{Raw: review.Raw, Signature: review.Signature})
	if err != nil || len(raw) > maxBytes {
		return ErrInvalid
	}
	return writePrivate(ctx, root, name, raw)
}

func supersedeLocalReview(ctx context.Context, root *os.Root, name string, saved localReviewRecord) error {
	raw, err := json.Marshal(saved)
	if err != nil || len(raw) > maxBytes {
		return ErrInvalid
	}
	audit := strings.TrimSuffix(name, ".json") + "-superseded-" + contracts.SHA256(raw) + ".json"
	return writePrivate(ctx, root, audit, raw)
}

func ReadLocalReview(path string, snapshot Snapshot, proposal ScheduledProposal, now time.Time) (*LocalReviewSummary, error) {
	statement, err := readReviewStatement(path, snapshot, proposal, now)
	if err != nil || statement == nil {
		return nil, err
	}
	pull := statement.Input.Pull
	state := "recorded"
	switch {
	case statement.Settings != snapshot.Revision || statement.Settings != proposal.Settings:
		state = "earlier_settings"
	case statement.ReviewedAt.After(proposal.MergedAt):
		state = "recorded_after_merge"
	}
	return &LocalReviewSummary{State: state, PullHead: pull.Head, Principal: statement.Principal,
		ReviewedAt: statement.ReviewedAt, Code: statement.Input.Code.Disposition.Outcome,
		Security: statement.Input.Security.Disposition.Outcome}, nil
}

// RetainedReviewDigest returns a binding for post-merge Solo verification only.
// Missing records leave the normal GitHub association requirement in force.
func RetainedReviewDigest(path string, snapshot Snapshot, t contracts.MergedReviewTarget, base string, now time.Time) (string, error) {
	if !t.Profiles.Solo {
		return "", nil
	}
	statement, err := readReviewStatement(path, snapshot, ScheduledProposal{
		Scope: t.Scope, Repository: t.Repository, PullID: t.PullID, PullNumber: t.PullNumber, PullHead: t.HeadSHA,
	}, now)
	if err != nil || statement == nil {
		return "", err
	}
	if statement.Settings != snapshot.Revision || statement.Input.Pull.Base != base ||
		!statement.ReviewedAt.Before(t.MergedAt) || statement.Input.Code.Disposition.Outcome != "accepted" ||
		statement.Input.Security.Disposition.Outcome != "accepted" {
		return "", nil
	}
	return contracts.Digest(*statement)
}

func readReviewStatement(path string, snapshot Snapshot, proposal ScheduledProposal, now time.Time) (*reviewevidence.LocalReviewStatement, error) {
	policy, err := snapshot.ReleasePolicy(proposal.Scope)
	if err != nil || policy.LocalReviews == nil {
		return nil, nil
	}
	if policy.GitHub == nil || *policy.GitHub != proposal.Repository {
		return nil, ErrDenied
	}
	root, err := openRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name, err := localReviewName(proposal.Scope, proposal.Repository.ID, proposal.PullID, proposal.PullHead)
	if err != nil {
		return nil, err
	}
	record, err := readLocalReview(root, name)
	if err != nil || record == nil {
		return nil, err
	}
	statement, err := reviewevidence.ReadSignedStatement(*policy.LocalReviews, record.Raw, record.Signature, now)
	if err != nil {
		return nil, err
	}
	pull := statement.Input.Pull
	if statement.Repository != proposal.Repository || pull.Scope != proposal.Scope ||
		pull.PullID != proposal.PullID || pull.PullNumber != proposal.PullNumber || pull.Head != proposal.PullHead {
		return nil, ErrConflict
	}
	return &statement, nil
}
