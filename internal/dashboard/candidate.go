package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReviewTarget binds browser evidence to a single listed task and candidate.
type ReviewTarget struct {
	RequestSHA256  string
	RunID          string
	Candidate      string
	EvidenceSHA256 string
}

type ReadReview func(context.Context, string, ReviewTarget) (any, error)

var ErrReviewManifest = errors.New("candidate manifest unavailable")

func serveCandidateReview(w http.ResponseWriter, r *http.Request, sockets []string, demo bool, read ReadReview) {
	query := r.URL.Query()
	source, err := strconv.Atoi(query.Get("source"))
	target := ReviewTarget{RequestSHA256: query.Get("request"), RunID: query.Get("run"),
		Candidate: query.Get("candidate"), EvidenceSHA256: query.Get("evidence")}
	if err != nil || source < 1 || len(target.RunID) > 128 || target.RunID == "" ||
		!contracts.IsDigest(target.RequestSHA256) || len(target.Candidate) > 128 ||
		(target.EvidenceSHA256 != "" && (!contracts.IsDigest(target.EvidenceSHA256) || target.Candidate == "")) {
		http.Error(w, "Select a current run to read evidence.", http.StatusBadRequest)
		return
	}

	var report any
	if demo {
		report = demoCandidateReview(source, target)
		if report == nil {
			http.Error(w, "Sample evidence is unavailable for this run.", http.StatusNotFound)
			return
		}
	} else {
		if source > len(sockets) {
			http.Error(w, "Select a current repository to read evidence.", http.StatusBadRequest)
			return
		}
		if read == nil {
			http.Error(w, "Start the console with the task’s --review-manifest to read its evidence.", http.StatusNotFound)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 42*time.Second)
		defer cancel()
		report, err = read(ctx, sockets[source-1], target)
		switch {
		case errors.Is(err, ErrReviewManifest):
			http.Error(w, "Start the console with the matching --review-manifest to read this task’s evidence.", http.StatusNotFound)
			return
		case err != nil:
			http.Error(w, "The exact evidence could not be confirmed. Refresh the run and try again.", http.StatusConflict)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(report)
}

func demoCandidateReview(id int, target ReviewTarget) any {
	report := demoSnapshot(time.Now().UTC())
	if id > len(report.Sources) {
		return nil
	}
	for _, run := range report.Sources[id-1].Runs {
		if run.RequestSHA256 != target.RequestSHA256 || run.Run.RunID != target.RunID ||
			run.CandidateRevision == "" || run.CandidateRevision != target.Candidate ||
			(target.EvidenceSHA256 != "" && run.EvidenceSHA256 != target.EvidenceSHA256) {
			continue
		}
		status, decision, ownerDetail := "pending", "awaiting_owner_review", "An owner decision is due for this sample candidate."
		if run.State == "handed-off" {
			status, decision, ownerDetail = "passed", "local_handoff_recorded", "The owner accepted the sample candidate."
		}
		owner := map[string]any{"name": "Owner decision", "status": status, "required_for_local_handoff": true, "detail": ownerDetail}
		unavailable := map[string]any{"name": "External CI", "status": "unavailable", "detail": "External CI and individual test results are unavailable in this sample."}
		verifier := map[string]any{"name": "Isolated behavioral verifier", "status": "passed", "required_for_local_handoff": true, "detail": "The sample assertions passed for this candidate."}
		checks := []map[string]any{owner, unavailable, verifier}
		if status == "passed" {
			checks[0], checks[1] = checks[1], checks[0]
		}
		out := map[string]any{"decision": decision, "attempt": 1, "checks": checks, "candidate_revision": run.CandidateRevision,
			"diff": map[string]string{"access": "review-source", "file": "publishing.py", "review_evidence_sha256": run.EvidenceSHA256}}
		if target.EvidenceSHA256 != "" {
			patch := "--- a/publishing.py\n+++ b/publishing.py\n@@ -16,2 +16,4 @@\n def publish(artifact):\n+    if artifact.digest != approved_digest:\n+        raise ValueError(\"Artifact approval changed\")\n     upload(artifact)\n"
			out["unified_diff"], out["unified_diff_sha256"] = patch, contracts.SHA256([]byte(patch))
		}
		return out
	}
	return nil
}
