package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func candidateCommand(ctx context.Context, args []string, help io.Writer) (any, error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(help, "Usage: factory candidate <prepare|inspect|snapshot> --enrollment FILE --ref FILE --root DIRECTORY")
		fmt.Fprintln(help, "Snapshot also requires --revision FULL_COMMIT_ID.")
		return nil, flag.ErrHelp
	}
	action := args[0]
	if action != "prepare" && action != "inspect" && action != "snapshot" {
		return nil, contracts.Reject(contracts.CodeInvalid, "unknown candidate command")
	}
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var enrollmentFile, refFile, root, revision string
	flags.StringVar(&enrollmentFile, "enrollment", "", "Reviewed repository enrollment JSON")
	flags.StringVar(&refFile, "ref", "", "Approved launch reference JSON")
	flags.StringVar(&root, "root", "", "Existing private directory for candidate worktrees")
	if action == "snapshot" {
		flags.StringVar(&revision, "revision", "", "Exact candidate commit to seal for review")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 || enrollmentFile == "" || refFile == "" || root == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the candidate enrollment, launch reference, and root")
	}
	enrollment, err := control.LoadEnrollment(enrollmentFile)
	if err != nil {
		return nil, err
	}
	var ref contracts.LaunchRef
	if err := jsoninput.Load(refFile, &ref); err != nil {
		return nil, err
	}
	if action == "prepare" {
		return candidate.Prepare(ctx, root, enrollment, ref)
	}
	if action == "snapshot" {
		return candidate.Snapshot(ctx, root, enrollment, ref, revision)
	}
	return candidate.Inspect(ctx, root, enrollment, ref)
}
