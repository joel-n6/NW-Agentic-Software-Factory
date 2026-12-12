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

type readExport func(context.Context, string, string, string) (contracts.EvidenceExport, error)

// EvidenceSource exposes selected manifests through bounded owner-socket reads.
type EvidenceSource struct {
	Requests []string
	Review   ReadReview
	Export   readExport
}

func serveEvidenceExport(w http.ResponseWriter, r *http.Request, sockets []string, demo bool, read readExport) {
	query := r.URL.Query()
	id, err := strconv.Atoi(query.Get("source"))
	request, runID, artifact := query.Get("request"), query.Get("run"), query.Get("artifact")
	if err != nil || id < 1 || (!demo && id > len(sockets)) ||
		!contracts.IsDigest(request) || !contracts.IsDigest(artifact) || runID == "" || len(runID) > 128 {
		http.Error(w, "Select a successful run with a recorded artifact.", http.StatusBadRequest)
		return
	}
	var result contracts.EvidenceExport
	if demo {
		result = demoEvidenceExport(id, request, runID)
	} else if read != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 14*time.Second)
		defer cancel()
		result, err = read(ctx, sockets[id-1], request, runID)
	}
	if errors.Is(err, ErrReviewManifest) || err == nil && result.Run.RunID == "" {
		http.Error(w, "No evidence export is configured for this run.", http.StatusNotFound)
		return
	}
	if err != nil || result.Run.RunID != runID || result.State != "SUCCEEDED" || result.EvidenceSHA256 != artifact {
		http.Error(w, "The retained evidence could not be confirmed for this run. Refresh and retry.", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="factory-evidence.json"`)
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(result)
}

func demoEvidenceExport(id int, request, runID string) contracts.EvidenceExport {
	sample := demoSnapshot(time.Now().UTC())
	if id > len(sample.Sources) {
		return contracts.EvidenceExport{}
	}
	source := sample.Sources[id-1]
	for _, run := range source.Runs {
		if run.RequestSHA256 != request || run.Run.RunID != runID || run.ArtifactSHA256 == "" {
			continue
		}
		result := contracts.EvidenceExport{SchemaVersion: contracts.Version, Scope: *source.Scope,
			Run: run.Run, Kind: "fixture", State: "SUCCEEDED", BaseRevision: contracts.SHA256([]byte("demo-base")),
			EvidenceSHA256: run.ArtifactSHA256}
		if run.State == "handed-off" {
			result.Kind = "delivery"
			result.Delivery = &contracts.DeliveryExport{CandidateRevision: run.CandidateRevision,
				RecordedVerificationSHA256: contracts.SHA256([]byte("demo-verification")),
				RecordedBundleSHA256:       contracts.SHA256([]byte("demo-bundle"))}
		}
		return result
	}
	return contracts.EvidenceExport{}
}
