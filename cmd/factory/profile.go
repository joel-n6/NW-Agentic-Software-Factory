package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/profiles"
)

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
	bundle, err := profiles.CompileFiles(ctx, configPath, requestPath)
	if err != nil {
		return nil, err
	}
	if verify {
		return profiles.Verify(outputRoot, bundle)
	}
	return profiles.Materialize(outputRoot, bundle)
}
