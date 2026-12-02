// factory-beads inspects approved local Beads sources without admitting work.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/beads"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	result, err := execute(ctx, args, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err == nil {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(result)
	}
	if err == nil {
		return 0
	}
	var failure *contracts.Error
	if !errors.As(err, &failure) {
		failure = contracts.Reject(contracts.CodeUnknown, "Beads read did not complete")
	}
	_ = json.NewEncoder(stderr).Encode(failure)
	return 1
}

func execute(ctx context.Context, args []string, help io.Writer) (beads.Result, error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(help, "Usage: factory-beads <ready|show> --config FILE --project-id ID --repository-id ID --source-id ID [--issue-id ID]")
		return beads.Result{}, flag.ErrHelp
	}
	command := args[0]
	if command != "ready" && command != "show" {
		return beads.Result{}, contracts.Reject(contracts.CodeInvalid, "factory-beads supports ready and show")
	}

	var configPath, issueID string
	var scope contracts.Scope
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&configPath, "config", "", "Operator-approved Beads source configuration file")
	flags.StringVar(&scope.ProjectID, "project-id", "", "Enrolled project identifier")
	flags.StringVar(&scope.RepositoryID, "repository-id", "", "Enrolled repository identifier")
	flags.StringVar(&scope.SourceID, "source-id", "", "Enrolled Beads source identifier")
	if command == "show" {
		flags.StringVar(&issueID, "issue-id", "", "Exact ID to read")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return beads.Result{}, err
		}
		return beads.Result{}, contracts.Reject(contracts.CodeInvalid, "invalid Beads read arguments")
	}
	if flags.NArg() != 0 || configPath == "" || (command == "show" && issueID == "") {
		return beads.Result{}, contracts.Reject(contracts.CodeInvalid, "provide an approved configuration, source scope and any required issue ID")
	}
	if err := scope.Validate(); err != nil {
		return beads.Result{}, err
	}
	var config beads.Config
	if err := jsoninput.Load(configPath, &config); err != nil {
		return beads.Result{}, err
	}
	intake, err := beads.Open(config)
	if err != nil {
		return beads.Result{}, err
	}
	if command == "show" {
		return intake.Show(ctx, scope, issueID)
	}
	return intake.Ready(ctx, scope)
}
