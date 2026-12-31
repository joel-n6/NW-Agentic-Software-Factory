// The observer has a separate signing identity, read-only repository access
// and no GitHub App keys. It accepts a target, never an outcome or a patch.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

var errHold = errors.New("independent acceptance unavailable")

const directory = "/Library/Application Support/NW Agentic Software Factory/Review Service"

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	result, err := run(ctx, os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "independent acceptance held")
		os.Exit(1)
	}
	if json.NewEncoder(os.Stdout).Encode(result) != nil {
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string) (any, error) {
	if len(args) == 1 && (args[0] == "enroll" || args[0] == "status") {
		var pub string
		err := useKey(args[0] == "enroll", func(k ed25519.PrivateKey) error {
			pub = base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey))
			return nil
		})
		return map[string]string{"public_key": pub}, err
	}
	if len(args) != 2 || args[0] != "evaluate" || os.Geteuid() == 0 {
		return nil, errHold
	}
	var request providerconfig.AcceptanceRequest
	if jsoninput.Load(args[1], &request) != nil {
		return nil, errHold
	}
	var reader struct {
		CLI    string `json:"github_cli"`
		Digest string `json:"github_cli_sha256"`
	}
	s, err := providerconfig.Load(directory)
	if err != nil {
		return nil, err
	}
	target, err := s.AcceptanceTarget(request)
	if err != nil {
		return nil, err
	}
	policy, err := s.ReleasePolicy(request.Pull.Scope)
	if err != nil || policy.Delegation == nil {
		return nil, errHold
	}
	g := policy.Delegation.Trial
	if g == nil {
		if jsoninput.Load(filepath.Join(directory, "observer.json"), &reader) != nil || !contracts.IsDigest(reader.Digest) || !filepath.IsAbs(reader.CLI) {
			return nil, errHold
		}
	}
	task, err := s.ObserverTask(request, time.Now())
	if err != nil {
		return nil, err
	}
	ctx, cleanup, err := g.OpenReader(ctx, target.Repository, reader.CLI, reader.Digest)
	if err != nil {
		return nil, err
	}
	var report string
	if task != "" {
		report, err = github.AcceptRepairTrial(ctx, target, task)
	} else {
		report, err = github.AcceptTrial(ctx, target)
	}
	if err = errors.Join(err, cleanup()); err != nil {
		return nil, err
	}
	current, err := providerconfig.Load(directory)
	if err != nil || current.Revision != s.Revision {
		return nil, errHold
	}
	var result providerconfig.SignedAcceptance
	err = useKey(false, func(k ed25519.PrivateKey) error {
		var signErr error
		result, signErr = current.AttestAcceptance(request, report, k)
		return signErr
	})
	return result, err
}
