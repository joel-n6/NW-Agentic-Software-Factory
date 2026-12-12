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

type PreviewSource struct {
	Requests []string
	Read     func(ctx context.Context, socket, request, run string) (any, error)
}

func serveDeliveryPreview(w http.ResponseWriter, r *http.Request, sockets []string, demo bool, preview PreviewSource) {
	query := r.URL.Query()
	id, err := strconv.Atoi(query.Get("source"))
	request, run := query.Get("request"), query.Get("run")
	if err != nil || id < 1 || (!demo && id > len(sockets)) ||
		!contracts.IsDigest(request) || run == "" || len(run) > 128 {
		http.Error(w, "Select a current run to read its delivery preview.", http.StatusBadRequest)
		return
	}
	var report any
	if demo {
		report = demoDeliveryPreview(id, request, run)
	} else if preview.Read != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 42*time.Second)
		defer cancel()
		report, err = preview.Read(ctx, sockets[id-1], request, run)
		if err != nil && !errors.Is(err, ErrReviewManifest) {
			http.Error(w, "The exact delivery preview could not be confirmed. Refresh and retry.", http.StatusConflict)
			return
		}
	}
	if report == nil {
		http.Error(w, "No delivery preview is configured for this task.", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(report)
}

func demoDeliveryPreview(id int, request, runID string) any {
	sample := demoSnapshot(time.Now().UTC())
	if id > len(sample.Sources) {
		return nil
	}
	source := sample.Sources[id-1]
	for _, run := range source.Runs {
		if run.RequestSHA256 == request && run.Run.RunID == runID && run.State == "waiting-for-input" {
			return map[string]any{
				"scope": source.Scope, "run": run.Run, "manifest_sha256": request,
				"state": "WAITING_PLAN", "dispatch_readiness": "not_inspected",
				"builder": map[string]string{"harness": "codex", "harness_version": contracts.CodexSmokeVersion,
					"model": contracts.CodexSmokeModel, "route": "synthetic-public-file-responses", "source": "enrolled_profile"},
				"spend": map[string]any{"state": "synthetic_no_provider_spend", "available_balance": "not_inspected"},
				"required_local_checks": []map[string]string{{"name": "Isolated Python CLI behavior"},
					{"name": "Exact Git candidate and bundle verification"}, {"name": "Owner approval on the exact candidate"}},
				"allowed_effects": map[string]string{"candidate_file": "tools/setup.py", "candidate_write": "private_snapshot_only",
					"source_checkout_write": "denied", "github_write": "separate_publication_approval", "task_source_write": "denied"},
				"next_human_decision": "review_exact_launch_plan",
			}
		}
	}
	return nil
}
