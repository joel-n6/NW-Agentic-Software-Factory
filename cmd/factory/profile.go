package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	factorycontext "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/profiles"
)

// The config is an operator input. A context request can select sources only
// within its enrolled pins; it cannot replace a role, launch, or native profile.
type profileConfig struct {
	SchemaVersion int                   `json:"schema_version"`
	Context       factorycontext.Config `json:"context"`
	Profile       profiles.Request      `json:"profile"`
}

func compileProfile(ctx context.Context, args []string, help io.Writer) (any, error) {
	verify := len(args) > 0 && args[0] == "verify"
	if verify {
		args = args[1:]
	}
	var configPath, requestPath, outputRoot string
	flags := flag.NewFlagSet("profile", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&configPath, "config", "", "Operator-reviewed context pins and versioned native profile JSON")
	flags.StringVar(&requestPath, "request", "", "Context query and source selection JSON")
	flags.StringVar(&outputRoot, "out", "", "Existing private directory outside Git worktrees for immutable launch inputs")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(help, "Usage: factory profile [verify] --config FILE --request FILE --out DIRECTORY")
			flags.SetOutput(help)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, "invalid profile arguments")
	}
	if flags.NArg() != 0 || configPath == "" || requestPath == "" || outputRoot == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply --config, --request, and --out; see factory profile --help")
	}
	var cfg profileConfig
	if err := jsoninput.Load(configPath, &cfg); err != nil {
		return nil, err
	}
	if cfg.SchemaVersion != profiles.Version {
		return nil, contracts.Reject(contracts.CodeInvalid, "unsupported profile configuration version")
	}
	var request factorycontext.Request
	if err := jsoninput.Load(requestPath, &request); err != nil {
		return nil, err
	}
	packet, err := factorycontext.Assemble(ctx, cfg.Context, request)
	if err != nil {
		return nil, err
	}
	cfg.Profile.SubjectRevision, err = factorycontext.VerifySubjectRevision(ctx, cfg.Context)
	if err != nil {
		return nil, err
	}
	bundle, err := profiles.Compile(cfg.Profile, packet)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, contracts.WithCause(contracts.CodeUnknown, "profile preparation deadline reached", err)
	}
	if verify {
		return profiles.Verify(outputRoot, bundle)
	}
	return profiles.Materialize(outputRoot, bundle)
}
