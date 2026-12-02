package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func operatorCommand(ctx context.Context, args []string, help io.Writer) (any, error) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(help, "Usage: factory operator <status|cancel|reconcile|clarify|approve|request-changes> --socket ABS --manifest FILE --run-id CHILD_RUN_ID")
		return nil, flag.ErrHelp
	}
	request := operator.Request{SchemaVersion: contracts.Version, Operation: args[0]}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	var socket, manifest, reviewFile, clarificationFile string
	if request.Operation == operator.Clarify {
		flags.StringVar(&clarificationFile, "reply", "", "Path to the exact clarification reply and private notes as JSON")
	}
	if request.Operation == contracts.DeliveryApprove || request.Operation == contracts.DeliveryRepair {
		flags.StringVar(&reviewFile, "review", "", "Path to the decision and its review notes as JSON")
	}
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
	var err error
	request.Manifest, err = control.LoadManifest(manifest)
	if err != nil {
		return nil, err
	}
	if reviewFile != "" {
		var review contracts.OperatorReview
		if err := jsoninput.Load(reviewFile, &review); err != nil {
			return nil, err
		}
		if review.Findings != "" && review.Decision.FindingsSHA256 == "" {
			review.Decision.FindingsSHA256 = contracts.SHA256([]byte(review.Findings))
		}
		request.Review = &review
	}
	if clarificationFile != "" {
		var reply contracts.OperatorClarification
		if err := jsoninput.Load(clarificationFile, &reply); err != nil {
			return nil, err
		}
		if reply.Notes != "" && reply.Reply.NotesSHA256 == "" {
			reply.Reply.NotesSHA256 = contracts.SHA256([]byte(reply.Notes))
		}
		request.Clarification = &reply
	}
	return operator.Call(ctx, socket, request)
}
