package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/dashboard"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func consoleEvidenceReaders(paths []string, demo bool) (dashboard.EvidenceSource, error) {
	if len(paths) == 0 {
		return dashboard.EvidenceSource{}, nil
	}
	if demo || len(paths) > 32 {
		return dashboard.EvidenceSource{}, errors.New("live console accepts up to 32 evidence manifests")
	}
	manifests := make(map[string]contracts.Manifest, len(paths))
	var source dashboard.EvidenceSource
	for i, path := range paths {
		manifest, err := control.LoadManifest(path)
		if err != nil {
			return dashboard.EvidenceSource{}, fmt.Errorf("evidence manifest %d could not be read", i+1)
		}
		digest, err := contracts.Digest(manifest)
		if err != nil {
			return dashboard.EvidenceSource{}, fmt.Errorf("evidence manifest %d could not be fingerprinted", i+1)
		}
		if _, exists := manifests[digest]; !exists {
			source.Requests = append(source.Requests, digest)
		}
		manifests[digest] = manifest
	}
	source.Review = func(ctx context.Context, socket string, target dashboard.ReviewTarget) (any, error) {
		manifest, found := manifests[target.RequestSHA256]
		if !found || !manifest.DeliverCandidate {
			return nil, dashboard.ErrReviewManifest
		}
		request := operator.Request{SchemaVersion: contracts.Version, Manifest: manifest, RunID: target.RunID}
		report, err := readReviewSummary(ctx, socket, request, target.EvidenceSHA256 != "")
		if err != nil {
			return nil, err
		}
		if report.Scope != manifest.Scope || report.TaskID != manifest.TaskID || report.Run.RunID != target.RunID ||
			report.RequestSHA256 != target.RequestSHA256 || report.CandidateRevision != target.Candidate ||
			(target.EvidenceSHA256 != "" && report.Diff.ReviewEvidenceSHA256 != target.EvidenceSHA256) {
			return nil, contracts.Reject(contracts.CodeConflict, "review changed")
		}
		return report, nil
	}
	source.Export = func(ctx context.Context, socket, digest, runID string) (contracts.EvidenceExport, error) {
		manifest, found := manifests[digest]
		if !found {
			return contracts.EvidenceExport{}, dashboard.ErrReviewManifest
		}
		return operator.CallExport(ctx, socket, operator.Request{SchemaVersion: contracts.Version,
			Operation: operator.Export, Manifest: manifest, RunID: runID})
	}
	return source, nil
}
