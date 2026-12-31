// Command factory-review-service is an opt-in one-shot process for a dedicated
// review identity. It has no merge capability and never accepts bytes to sign.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

const directory = "/Library/Application Support/NW Agentic Software Factory/Review Service"

var errHold = errors.New("review service unavailable or not enrolled")

type installation struct {
	Signer *appsign.Pin                 `json:"review_signer,omitempty"`
	CLI    string                       `json:"github_cli"`
	Digest string                       `json:"github_cli_sha256"`
	App    github.AppInstallationTarget `json:"review_app"`
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	result, err := run(ctx, os.Args[1:], os.Stdin)
	if err != nil {
		// Never print CLI output, an input document or credentials.
		reason := "verification_failed"
		switch {
		case errors.Is(err, errHold):
			reason = "service_identity_unavailable"
		case errors.Is(err, providerconfig.ErrConflict):
			reason = "revision_or_evidence_changed"
		case errors.Is(err, providerconfig.ErrDenied):
			reason = "delegation_or_acceptance_missing"
		}
		fmt.Fprintf(os.Stderr, "{\"state\":\"hold\",\"reason\":%q}\n", reason)
		os.Exit(1)
	}
	if json.NewEncoder(os.Stdout).Encode(result) != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, input io.Reader) (answer any, runErr error) {
	if len(args) == 1 && args[0] == "repair" && os.Geteuid() != 0 {
		return decideRepair(ctx, input)
	}
	if len(args) == 1 && args[0] == "trial-preflight" && os.Geteuid() != 0 {
		return trialPreflight(ctx, input)
	}
	if len(args) == 1 && args[0] == "trial-status" && os.Geteuid() != 0 {
		var install installation
		if jsoninput.Load(filepath.Join(directory, "installation.json"), &install) != nil || install.Signer == nil || install.Signer.Check(install.App.AppID) != nil {
			return nil, errHold
		}
		return struct {
			App github.AppInstallationTarget `json:"app"`
			Pin appsign.Pin                  `json:"pin"`
		}{install.App, *install.Signer}, nil
	}
	if len(args) == 1 && (args[0] == "enroll" || args[0] == "status") {
		var public string
		err := useKey(args[0] == "enroll", func(k ed25519.PrivateKey) error {
			challenge := []byte("nwaf-review-service-health-v1")
			pub := k.Public().(ed25519.PublicKey)
			if !ed25519.Verify(pub, challenge, ed25519.Sign(k, challenge)) {
				return errHold
			}
			public = base64.StdEncoding.EncodeToString(pub)
			return nil
		})
		return map[string]string{"public_key": public}, err
	}
	if len(args) != 2 || os.Geteuid() == 0 {
		return nil, errHold
	}
	op := args[0]
	switch op {
	case "decide", "gate", "code", "security", "policy":
	default:
		return nil, errHold
	}
	saved, err := providerconfig.Load(directory)
	if err != nil {
		return nil, errHold
	}
	var install installation
	if err = jsoninput.Load(filepath.Join(directory, "installation.json"), &install); err != nil {
		return nil, errHold
	}
	var a providerconfig.SignedAcceptance
	if err = jsoninput.Load(args[1], &a); err != nil {
		return nil, providerconfig.ErrDenied
	}
	policy, err := saved.CheckAcceptance(a)
	if err != nil {
		return nil, err
	}
	o := a.Observation
	d := policy.Delegation
	// Avoid stranding mixed human/service decisions on a single GitHub head.
	// A service may produce a private decision under Ask but cannot publish.
	if op != "decide" && d.Merge != "automatic" {
		return nil, providerconfig.ErrDenied
	}
	if g := d.Trial; g != nil && (!g.SigningReady(policy.Reviews.Code.AppID) || install.App != g.Signing.Reviewer ||
		install.Signer == nil || install.Signer.AppID != install.App.AppID || install.Signer.PublicSHA256 != g.Signing.ReviewerKey) {
		return nil, errHold
	}
	if install.App.AppID != policy.Reviews.Code.AppID || d.Trial == nil && (!contracts.IsDigest(install.Digest) || !filepath.IsAbs(install.CLI)) {
		return nil, errHold
	}
	// A cached decision must not outlive availability of the enrolled identity.
	if err = useKey(false, func(k ed25519.PrivateKey) error {
		if base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)) != d.Service.PublicKey {
			return errHold
		}
		return nil
	}); err != nil {
		return nil, err
	}
	ctx, closeReader, err := d.Trial.OpenReader(ctx, o.Repository, install.CLI, install.Digest)
	if err != nil {
		return nil, errHold
	}
	defer func() { runErr = errors.Join(runErr, closeReader()) }()
	var target github.DelegatedTarget
	if op != "decide" && d.Trial != nil && d.Trial.Repair != nil {
		target, err = saved.RepairPublicationTarget(a)
	} else {
		target, err = saved.AcceptedReviewTarget(a)
	}
	if err != nil {
		return nil, err
	}
	proof, err := github.ObserveDelegatedReview(ctx, target)
	if err != nil {
		return nil, err
	}
	decision, err := providerconfig.RecordServiceDecision(ctx, directory, a, proof, func(raw []byte) ([]byte, error) {
		var sig []byte
		err := useKey(false, func(k ed25519.PrivateKey) error {
			if base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)) != d.Service.PublicKey {
				return errHold
			}
			sig = ed25519.Sign(k, raw)
			return nil
		})
		return sig, err
	})
	if err != nil {
		return nil, err
	}
	digest, err := contracts.Digest(decision.Statement)
	if err != nil {
		return nil, err
	}
	if op == "decide" {
		return decision, nil
	}
	recheck := func(ctx context.Context) error {
		latest, err := github.ObserveDelegatedReview(ctx, target)
		if err != nil {
			return err
		}
		s, err := providerconfig.Load(directory)
		if err != nil || !decision.ValidFor(s, a, latest) {
			return providerconfig.ErrConflict
		}
		return nil
	}
	if op == "gate" {
		if err = github.ConfirmDelegatedMerge(ctx, target, digest); err != nil {
			return nil, err
		}
		if err = recheck(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"state": "seven_checks_verified", "pull": o.Pull, "service_statement_sha256": digest}, nil
	}
	plan, err := github.PreviewReviewChecks(ctx, o.Repository, o.Pull, policy.Branch, *policy.Reviews, digest, "accepted", "accepted")
	if err != nil {
		return nil, err
	}
	plan, err = github.MachinePlan(plan)
	if err != nil {
		return nil, err
	}
	measured, err := contracts.Digest(plan)
	if err != nil {
		return nil, err
	}
	check := plan.Code
	if op == "security" {
		check = plan.Security
	}
	if op == "policy" {
		check = *plan.Policy
	}
	intent := providerconfig.ReviewCheckReservation{Scope: o.Pull.Scope, Repository: o.Repository.ID, Head: o.Pull.Head, AppID: check.Producer.AppID, Context: check.Producer.Name, Settings: saved.Revision, Plan: measured}
	// In unattended mode the service obtains its own short-lived JWT only
	// after verifying both the live evidence and the signed grant.
	if install.Signer != nil {
		input, err = install.Signer.Reader(install.App.AppID)
		if err != nil {
			return nil, errHold
		}
	}
	return github.PublishReviewCheck(ctx, plan, op, policy.Strategy, install.App, input, func(ctx context.Context) (bool, error) {
		if err := recheck(ctx); err != nil {
			return false, err
		}
		return providerconfig.ReserveReviewCheck(ctx, directory, intent)
	})
}

// The repair service accepts only a bounded private request on stdin. It
// returns a signature for the enrolled correction, never the original input.
func decideRepair(ctx context.Context, input io.Reader) (any, error) {
	if input == nil {
		return nil, errHold
	}
	raw, err := io.ReadAll(io.LimitReader(input, jsoninput.MaxDraftRepairBytes+1))
	var request providerconfig.RepairServiceRequest
	if err != nil || jsoninput.DecodeDraftRepair(raw, &request, func() bool { return request.Decision.Service.Principal != "" }) != nil || request.Validate(time.Now()) != nil {
		return nil, providerconfig.ErrDenied
	}
	var install installation
	if jsoninput.Load(filepath.Join(directory, "installation.json"), &install) != nil || install.Signer == nil || install.App.AppID != install.Signer.AppID {
		return nil, errHold
	}
	signature, err := providerconfig.AuthorizeServiceRepair(ctx, directory, request, install.App, install.Signer.PublicSHA256, func(authority contracts.LocalReviewAuthority, message []byte) ([]byte, error) {
		var sig []byte
		err := useKey(false, func(k ed25519.PrivateKey) error {
			if base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)) != authority.PublicKey || ctx.Err() != nil || request.Validate(time.Now()) != nil {
				return errHold
			}
			sig = ed25519.Sign(k, message)
			return nil
		})
		return sig, err
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"signature": signature}, nil
}
