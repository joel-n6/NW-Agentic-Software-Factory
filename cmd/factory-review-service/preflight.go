package main

import (
	"context"
	"io"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// The offline trial-status challenge stays available for provisioning.
// Preflight additionally requires a live installation lookup under a current
// automatic policy. Only public pins and the verified selector leave the helper.
func trialPreflight(ctx context.Context, input io.Reader) (any, error) {
	var q providerconfig.TrialProbe
	raw, err := io.ReadAll(io.LimitReader(input, 4097))
	if err != nil || len(raw) > 4096 || jsoninput.Decode(raw, &q) != nil ||
		q.Scope.Validate() != nil || !contracts.IsDigest(q.Revision) || ctx.Err() != nil {
		return nil, errHold
	}
	saved, err := providerconfig.Load(directory)
	if err != nil {
		return nil, errHold
	}
	p, err := saved.TrialProbePolicy(q, time.Now())
	if err != nil {
		return nil, errHold
	}
	var install installation
	if jsoninput.Load(filepath.Join(directory, "installation.json"), &install) != nil {
		return nil, errHold
	}
	b, err := github.InstalledReader()
	if err != nil || !matchesTrialInstallation(p, install, b) || install.Signer.Check(install.App.AppID) != nil {
		return nil, errHold
	}
	auth, err := install.Signer.Reader(install.App.AppID)
	if err != nil || github.CheckReviewerInstallation(ctx, *p.GitHub, install.App, auth) != nil {
		return nil, errHold
	}
	current, err := providerconfig.Load(directory)
	if err != nil || ctx.Err() != nil {
		return nil, errHold
	}
	if _, err = current.TrialProbePolicy(q, time.Now()); err != nil {
		return nil, errHold
	}
	return struct {
		Verified providerconfig.TrialProbe    `json:"verified"`
		App      github.AppInstallationTarget `json:"app"`
		Pin      appsign.Pin                  `json:"pin"`
	}{q, install.App, *install.Signer}, nil
}

func matchesTrialInstallation(p providerconfig.ReleasePolicy, i installation, b github.ReaderBinding) bool {
	g := p.Delegation.Trial
	s := g.Signing
	return (g.Repair == nil || b.RepairFile == g.Repair.File) &&
		b.Repository == *p.GitHub && b.Issue == g.Issue && b.Reader == *s.Reader &&
		i.App == s.Reviewer && i.Signer != nil && i.Signer.AppID == i.App.AppID && i.Signer.PublicSHA256 == s.ReviewerKey
}
