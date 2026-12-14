package providerconfig

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type ReviewCheckReservation struct {
	Scope      contracts.Scope `json:"scope"`
	Repository uint64          `json:"repository_id,string"`
	Head       string          `json:"head_sha"`
	AppID      uint64          `json:"app_id,string"`
	Context    string          `json:"context"`
	Settings   string          `json:"settings_revision"`
	Plan       string          `json:"plan_sha256"`
}

// ReserveReviewCheck fences one attempt per exact repo, App, head and context.
// Removing a reservation is outside the normal publishing path.
func ReserveReviewCheck(ctx context.Context, path string, intent ReviewCheckReservation) (bool, error) {
	if intent.Scope.Validate() != nil || !gitRevision.MatchString(intent.Head) ||
		!contracts.IsDigest(intent.Settings) || !contracts.IsDigest(intent.Plan) {
		return false, ErrInvalid
	}
	root, err := openRoot(path)
	if err != nil {
		return false, err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	snapshot, err := load(root)
	if err != nil {
		return false, err
	}
	if snapshot.Revision != intent.Settings {
		return false, ErrConflict
	}
	policy, err := snapshot.ReleasePolicy(intent.Scope)
	producer := contracts.ReviewCheck{AppID: intent.AppID, Name: intent.Context}
	if err != nil || policy.GitHub == nil || policy.GitHub.ID != intent.Repository || policy.Reviews == nil ||
		policy.LocalReviews == nil {
		return false, ErrDenied
	}
	soloPolicy := policy.Reviews.Solo && producer.Name == contracts.SoloCheckName && producer.AppID == policy.Reviews.Code.AppID
	if !soloPolicy && policy.Reviews.Code != producer && policy.Reviews.Security != producer {
		return false, ErrDenied
	}
	key, err := contracts.Digest(struct {
		Repository uint64 `json:"repository_id,string"`
		Head       string `json:"head_sha"`
		AppID      uint64 `json:"app_id,string"`
		Context    string `json:"context"`
	}{intent.Repository, intent.Head, intent.AppID, intent.Context})
	if err != nil {
		return false, err
	}
	name := "review-check-" + key + ".json"
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return false, err
	}
	if err := writePrivate(ctx, root, name, raw); err != nil {
		return false, err
	}
	return true, nil
}
