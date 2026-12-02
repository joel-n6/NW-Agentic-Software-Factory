package main

import (
	"context"
	"flag"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func draftObserve(ctx context.Context, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("draft-observe", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	enrollmentPath := flags.String("enrollment", "", "Independent local repository enrollment JSON")
	targetPath := flags.String("target", "", "Operator-pinned existing draft and check JSON")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 || *enrollmentPath == "" || *targetPath == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply --enrollment and --target")
	}
	e, err := control.LoadEnrollment(*enrollmentPath)
	if err != nil {
		return nil, err
	}
	var target github.Target
	if err := jsoninput.Load(*targetPath, &target); err != nil {
		return nil, err
	}
	return github.Observe(ctx, e, target)
}
