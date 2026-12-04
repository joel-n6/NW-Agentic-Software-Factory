package main

import (
	"context"
	"errors"
	"flag"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

func preRunCommand(ctx context.Context, args []string, help io.Writer) (control.DeliveryPreRun, error) {
	flags := flag.NewFlagSet("pre-run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	enrollment := flags.String("enrollment", "", "Exact enrolled delivery configuration JSON")
	config := flags.String("delivery-config", "", "Independently reviewed private delivery configuration JSON")
	manifest := flags.String("manifest", "", "Exact candidate delivery task manifest JSON")
	socket := flags.String("socket", "", "Absolute owner-only operator socket for an existing run")
	runID := flags.String("run-id", "", "Exact child run ID for the existing run")
	prepared := flags.String("prepared-attempt", "", "Private JSON output of prepare-attempt without a grant")
	budget := flags.String("spend-enrollment", "", "Private reviewed spend enrollment for this exact launch")
	budgetDigest := flags.String("spend-enrollment-sha256", "", "SHA-256 of the independently reviewed spend enrollment file")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return control.DeliveryPreRun{}, err
		}
		return control.DeliveryPreRun{}, contracts.Reject(contracts.CodeInvalid, "invalid pre-run options")
	}
	if flags.NArg() != 0 || *enrollment == "" || *config == "" || *manifest == "" || (*socket == "") != (*runID == "") ||
		(*prepared != "" || *budget != "") && *socket == "" ||
		(*budget == "") != (*budgetDigest == "") || *budget != "" && !contracts.IsDigest(*budgetDigest) {
		return control.DeliveryPreRun{}, contracts.Reject(contracts.CodeInvalid, "pre-run requires an enrollment, delivery config and manifest; supply a socket and run ID together, and a reviewed spend enrollment and digest only for that run")
	}
	e, err := control.LoadEnrollment(*enrollment)
	if err != nil {
		return control.DeliveryPreRun{}, err
	}
	var cfg control.ClampDeliveryConfig
	if err := jsoninput.Load(*config, &cfg); err != nil {
		return control.DeliveryPreRun{}, err
	}
	m, err := control.LoadManifest(*manifest)
	if err != nil {
		return control.DeliveryPreRun{}, err
	}
	var a *contracts.Admission
	var readStatus func(context.Context) (contracts.Admission, error)
	if *socket != "" {
		request := operator.Request{SchemaVersion: contracts.Version,
			Operation: operator.Status, RunID: *runID, Manifest: m}
		readStatus = func(ctx context.Context) (contracts.Admission, error) {
			return operator.Call(ctx, *socket, request)
		}
		status, err := readStatus(ctx)
		if err != nil {
			return control.DeliveryPreRun{}, err
		}
		a = &status
	}
	var loadInputs func() (control.PreRunInputs, error)
	if *prepared != "" || *budget != "" {
		loadInputs = func() (control.PreRunInputs, error) {
			var out control.PreRunInputs
			if *budget != "" {
				terms, err := spend.LoadPinnedPendingEnrollmentMetadata(*budget, *budgetDigest)
				switch {
				case err == nil:
					out.Spend = &terms
				case !spend.PricingEvidenceUnavailable(err):
					return control.PreRunInputs{}, err
				}
			}
			if *prepared != "" {
				preview, err := control.LoadDeliveryPreparation(*prepared)
				switch {
				case err == nil:
					out.Preparation = &preview
				case control.DeliveryInputUnavailable(err):
					out.PreparationUnavailable = true
				default:
					return control.PreRunInputs{}, err
				}
			}
			return out, nil
		}
	}
	return control.InspectDeliveryPreRun(ctx, e, cfg, m, a, readStatus, loadInputs)
}
