package dashboard

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func serveReleasePublication(w http.ResponseWriter, r *http.Request, directory string) {
	query := r.URL.Query()
	scope := contracts.Scope{ProjectID: query.Get("project"), RepositoryID: query.Get("repository"), SourceID: query.Get("source")}
	revision := query.Get("revision")
	if directory == "" || scope.Validate() != nil || !contracts.IsDigest(revision) {
		http.Error(w, "Publication readback needs a repository scope and current settings revision.", http.StatusBadRequest)
		return
	}
	report, err := providerconfig.ObserveApprovedPublication(r.Context(), directory, scope, revision)
	switch {
	case errors.Is(err, providerconfig.ErrDenied):
		http.Error(w, "No dated publication approval is available for this window.", http.StatusNotFound)
	case errors.Is(err, providerconfig.ErrConflict):
		http.Error(w, "The approval or its settings changed. Reload before checking.", http.StatusConflict)
	case err != nil:
		http.Error(w, "GitHub publication could not be confirmed.", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	}
}

func serveReleaseBuild(w http.ResponseWriter, r *http.Request, directory string) {
	query := r.URL.Query()
	scope := contracts.Scope{ProjectID: query.Get("project"), RepositoryID: query.Get("repository"), SourceID: query.Get("source")}
	revision := query.Get("revision")
	run, runErr := strconv.ParseUint(query.Get("run"), 10, 64)
	attempt, attemptErr := strconv.ParseUint(query.Get("attempt"), 10, 64)
	if directory == "" || scope.Validate() != nil || !contracts.IsDigest(revision) ||
		runErr != nil || run == 0 || attemptErr != nil || attempt == 0 {
		http.Error(w, "The build readback needs a saved repository scope, settings revision and exact run attempt.", http.StatusBadRequest)
		return
	}
	report, err := providerconfig.ObserveSelectedBuild(r.Context(), directory, scope, revision, run, attempt)
	switch {
	case errors.Is(err, providerconfig.ErrDenied):
		http.Error(w, "This repository has no eligible release proposal.", http.StatusNotFound)
	case errors.Is(err, providerconfig.ErrConflict):
		http.Error(w, "A current candidate selection is required. Reload before retrying.", http.StatusConflict)
	case err != nil:
		http.Error(w, "The build evidence could not be read.", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	}
}

func serveReleaseReviews(w http.ResponseWriter, r *http.Request, directory string) {
	query := r.URL.Query()
	scope := contracts.Scope{ProjectID: query.Get("project"), RepositoryID: query.Get("repository"), SourceID: query.Get("source")}
	revision := query.Get("revision")
	if directory == "" || scope.Validate() != nil || !contracts.IsDigest(revision) {
		http.Error(w, "The release review request needs a saved repository scope and settings revision.", http.StatusBadRequest)
		return
	}
	if query.Has("pull") {
		number, err := strconv.ParseUint(query.Get("pull"), 10, 64)
		if err != nil || number == 0 || len(query["pull"]) != 1 {
			http.Error(w, "Supply a single PR number.", http.StatusBadRequest)
			return
		}
		saved, err := providerconfig.Load(directory)
		if err != nil || saved.Revision != revision {
			http.Error(w, "Reload the saved settings.", http.StatusConflict)
			return
		}
		policy, err := saved.ReleasePolicy(scope)
		if err != nil || policy.GitHub == nil || policy.Reviews == nil {
			http.Error(w, "Save the repository and both review producers.", http.StatusNotFound)
			return
		}
		report, err := github.ObserveOpenReviews(r.Context(), scope, *policy.GitHub, policy.Branch, number, *policy.Reviews, "")
		if err != nil {
			http.Error(w, "Cannot verify a ready PR in this repository. Hold merge.", http.StatusServiceUnavailable)
			return
		}
		current, err := providerconfig.Load(directory)
		if err != nil || current.Revision != revision {
			http.Error(w, "Settings changed. Reload and retry.", http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
		return
	}
	target, err := providerconfig.ReviewTarget(directory, scope, revision, time.Now())
	switch {
	case errors.Is(err, providerconfig.ErrDenied):
		http.Error(w, "This repository has no current proposal with two configured review sources.", http.StatusNotFound)
		return
	case errors.Is(err, providerconfig.ErrConflict):
		http.Error(w, "The saved proposal or settings changed. Reload before checking.", http.StatusConflict)
		return
	case err != nil:
		http.Error(w, "The retained release proposal could not be read.", http.StatusServiceUnavailable)
		return
	}
	result, err := github.ObserveMergedReviewGates(r.Context(), target)
	if err != nil {
		http.Error(w, "The review evidence could not be read.", http.StatusServiceUnavailable)
		return
	}
	current, err := providerconfig.ReviewTarget(directory, scope, revision, time.Now())
	if err != nil || current != target {
		http.Error(w, "The saved proposal or settings changed. Reload before checking.", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func serveMergeProtection(w http.ResponseWriter, r *http.Request, directory string) {
	query := r.URL.Query()
	scope := contracts.Scope{ProjectID: query.Get("project"), RepositoryID: query.Get("repository"), SourceID: query.Get("source")}
	revision := query.Get("revision")
	if directory == "" || scope.Validate() != nil || !contracts.IsDigest(revision) {
		http.Error(w, "Merge protection readback needs a saved repository scope and revision.", http.StatusBadRequest)
		return
	}
	report, err := providerconfig.ObserveMergeProtection(r.Context(), directory, scope, revision, github.MergeOwnerReadback{})
	switch {
	case errors.Is(err, providerconfig.ErrDenied):
		http.Error(w, "This scope has no saved public GitHub repository.", http.StatusNotFound)
	case errors.Is(err, providerconfig.ErrConflict):
		http.Error(w, "Repository settings changed. Reload before checking.", http.StatusConflict)
	case err != nil:
		http.Error(w, "GitHub merge protection could not be read.", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	}
}
