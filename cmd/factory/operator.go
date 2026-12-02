package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func operatorCommand(ctx context.Context, args []string, help io.Writer) (any, error) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(help, "Usage: factory operator <status|cancel|reconcile> --socket ABS --manifest FILE --run-id CHILD_RUN_ID")
		return nil, flag.ErrHelp
	}
	request := operator.Request{SchemaVersion: contracts.Version, Operation: args[0]}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	var socket, manifest string
	flags.StringVar(&socket, "socket", "", "Absolute owner-only operator socket")
	flags.StringVar(&manifest, "manifest", "", "The existing task manifest")
	flags.StringVar(&request.RunID, "run-id", "", "The exact already admitted child run ID")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 || socket == "" || manifest == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "operator requires a socket, task manifest and exact child run")
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	var err error
	request.Manifest, err = control.LoadManifest(manifest)
	if err != nil {
		return nil, err
	}
	return operator.Call(ctx, socket, request)
}
