package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/dashboard"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

type consolePreviewInput struct {
	SchemaVersion int         `json:"schema_version"`
	Manifest      string      `json:"manifest"`
	Evidence      preRunFiles `json:"evidence"`
}

func consolePreviewReader(paths []string, demo bool) (dashboard.PreviewSource, error) {
	if len(paths) == 0 {
		return dashboard.PreviewSource{}, nil
	}
	if demo || len(paths) > 32 {
		return dashboard.PreviewSource{}, errors.New("live console accepts up to 32 delivery preview records")
	}
	type binding struct {
		Manifest contracts.Manifest
		Files    preRunFiles
	}
	allowed := make(map[string]binding, len(paths))
	var source dashboard.PreviewSource
	for i, path := range paths {
		var input consolePreviewInput
		if err := jsoninput.Load(path, &input); err != nil || !input.valid() {
			return dashboard.PreviewSource{}, fmt.Errorf("delivery preview %d requires a valid record with absolute paths", i+1)
		}
		manifest, err := control.LoadManifest(input.Manifest)
		if err != nil || !manifest.DeliverCandidate {
			return dashboard.PreviewSource{}, fmt.Errorf("delivery preview %d requires a delivery manifest", i+1)
		}
		digest, err := contracts.Digest(manifest)
		if _, duplicate := allowed[digest]; err != nil || duplicate {
			return dashboard.PreviewSource{}, fmt.Errorf("delivery preview %d requires a unique manifest digest", i+1)
		}
		allowed[digest] = binding{Manifest: manifest, Files: input.Evidence}
		source.Requests = append(source.Requests, digest)
	}
	source.Read = func(ctx context.Context, socket, request, run string) (any, error) {
		item, found := allowed[request]
		if !found {
			return nil, dashboard.ErrReviewManifest
		}
		report, err := readPreRun(ctx, item.Files, item.Manifest, socket, run)
		if err != nil {
			return nil, err
		}
		if report.Run == nil || report.Run.RunID != run || report.ManifestSHA256 != request || report.Scope != item.Manifest.Scope {
			return nil, contracts.Reject(contracts.CodeConflict, "delivery preview no longer matches the selected run")
		}
		return report, nil
	}
	return source, nil
}

func (p consolePreviewInput) valid() bool {
	if p.SchemaVersion != contracts.Version || p.Manifest == "" || p.Evidence.Enrollment == "" || p.Evidence.Config == "" ||
		(p.Evidence.Budget == "") != (p.Evidence.BudgetDigest == "") ||
		p.Evidence.Budget != "" && !contracts.IsDigest(p.Evidence.BudgetDigest) {
		return false
	}
	for _, path := range []string{p.Manifest, p.Evidence.Enrollment, p.Evidence.Config, p.Evidence.Prepared, p.Evidence.Budget} {
		if path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
			return false
		}
	}
	return true
}
