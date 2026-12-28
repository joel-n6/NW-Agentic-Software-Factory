// factoryd polls Temporal for the credential-free development fixture.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/broker"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--serve-startup-notices" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := control.ServeStartupNotices(ctx)
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "Startup notices unavailable. Check the installed binding and service account.")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "--unattended-trial" || os.Args[1] == "--check-unattended-trial") {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		run := control.RunUnattendedTrial
		if os.Args[1] == "--check-unattended-trial" {
			run = control.CheckUnattendedTrial
		}
		if err := run(ctx, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "Unattended trial held:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--installation-protocol" {
		fmt.Println(control.DaemonInstallationProtocol)
		return
	}
	flags := flag.NewFlagSet("factoryd", flag.ContinueOnError)
	path := flags.String("enrollment", "", "trusted fixture enrollment JSON")
	workerConfig := flags.String("worker-config", "", "operator configuration for the enrolled deterministic worker")
	deliveryConfig := flags.String("delivery-config", "", "reviewed single-file delivery configuration")
	bindDelivery := flags.Bool("bind-delivery", false, "print a fresh delivery-bound enrollment and exit")
	operatorSocket := flags.String("operator-socket", "", "absolute owner-only socket path for an enrolled operator")
	operatorReceipt := flags.String("operator-receipt", "", "existing verified receipt for the socket's enrollment")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			return
		}
		os.Exit(2)
	}
	if *path == "" || flags.NArg() != 0 || (*bindDelivery && (*deliveryConfig == "" || *operatorSocket != "")) || (*workerConfig != "" && *deliveryConfig != "") {
		fmt.Fprintln(os.Stderr, "factoryd requires --enrollment PATH and no positional arguments")
		os.Exit(2)
	}
	if (*operatorSocket == "") != (*operatorReceipt == "") {
		fmt.Fprintln(os.Stderr, "factoryd requires --operator-socket and --operator-receipt together")
		os.Exit(2)
	}
	if err := run(*path, *workerConfig, *deliveryConfig, *bindDelivery, *operatorSocket, *operatorReceipt); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path, workerConfig, deliveryConfig string, bindDelivery bool, socket, receiptPath string) error {
	e, err := control.LoadEnrollment(path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	installation, release, err := control.PinRunningInstallation(startup, "factoryd")
	if err != nil {
		return err
	}
	defer release()
	var delivery control.ClampDeliveryConfig
	if deliveryConfig != "" {
		if err := jsoninput.Load(deliveryConfig, &delivery); err != nil {
			return err
		}
		if bindDelivery {
			bound, err := control.BindClampDelivery(e, delivery)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(bound)
		}
	}
	c, err := control.OpenInstalled(startup, e, installation, false)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.VerifyServing(startup); err != nil {
		return err
	}
	cancel()
	serve := c.Serve
	if deliveryConfig != "" {
		serve = func(ctx context.Context) error { return c.ServeClampDelivery(ctx, delivery) }
	}
	if workerConfig != "" {
		var cfg lima.WorkerConfig
		if err := jsoninput.Load(workerConfig, &cfg); err != nil {
			return err
		}
		serve = func(ctx context.Context) error { return c.ServeWithWorker(ctx, cfg) }
	}
	if socket == "" {
		return serve(ctx)
	}
	receipt, err := control.LoadReceipt(receiptPath)
	if err != nil {
		return err
	}
	verify, done := context.WithTimeout(ctx, 10*time.Second)
	err = c.VerifyOperatorReceipt(verify, receipt)
	done()
	if err != nil {
		return err
	}
	views := operator.ViewHandlers{
		List: func(call context.Context, after string) (contracts.OperatorWorkPage, error) {
			page, err := c.OperatorWork(call, receipt, after, delivery)
			if err == nil && delivery.Native.CredentialBroker {
				broker.ObserveAttemptSpend(call, page.Items)
			}
			return page, err
		},
		Export: func(call context.Context, request operator.Request) (contracts.EvidenceExport, error) {
			return c.OperatorExport(call, receipt, request.Manifest, request.RunID)
		},
	}
	if deliveryConfig != "" {
		views.ReviewSource = func(call context.Context, request operator.Request) (contracts.OperatorReviewSource, error) {
			if request.RetainedHandoff {
				return c.OperatorRetainedReviewSource(call, receipt, request.Manifest, request.RunID, request.EvidenceSHA256, delivery)
			}
			if request.Operation == operator.ReviewSummarySource {
				return c.OperatorSummaryReviewSource(call, receipt, request.Manifest, request.RunID, request.EvidenceSHA256, delivery)
			}
			return c.OperatorReviewSource(call, receipt, request.Manifest, request.RunID, request.EvidenceSHA256, delivery)
		}
	}
	server, err := operator.BindWithViews(ctx, socket, func(call context.Context, uid uint32, request operator.Request) (contracts.Admission, error) {
		if request.Operation == operator.ExecutedVerification || request.Operation == operator.UnstartedVerification {
			return c.OperatorVerificationRejection(call, receipt, request.Manifest, request.RunID, request.EvidenceSHA256, delivery,
				request.Operation == operator.UnstartedVerification)
		}
		if request.Operation == operator.Status {
			return c.OperatorStatus(call, receipt, request.Manifest, request.RunID)
		}
		if request.DraftRepair != nil {
			if deliveryConfig == "" {
				return contracts.Admission{}, contracts.Reject(contracts.CodeConflict, "post-draft repair requires the enrolled delivery configuration")
			}
			return c.SubmitDraftRepair(call, receipt, request.Manifest, request.RunID, uid, *request.DraftRepair, delivery)
		}
		if request.Clarification != nil {
			return c.SubmitClarification(call, receipt, request.Manifest, request.RunID, uid, *request.Clarification)
		}
		if request.Review != nil {
			return c.SubmitOperatorReview(call, receipt, request.Manifest, request.RunID, uid, *request.Review)
		}
		if request.Manifest.DeliverCandidate {
			return c.SignalOperatorDelivery(call, receipt, request.Manifest, request.RunID, request.Operation)
		}
		return c.SignalOperatorProcess(call, receipt, request.Manifest, request.RunID, request.Operation == operator.Cancel)
	}, views)
	if err != nil {
		return err
	}
	finished := make(chan error, 1)
	go func() {
		err := server.Serve()
		if err != nil {
			stop()
		}
		finished <- err
	}()
	var drained chan error
	if installation.GenerationSHA256() != "" {
		drained = make(chan error, 1)
		go func() {
			<-ctx.Done()
			drained <- server.Shutdown(context.Background())
		}()
	}
	pollerErr := serve(ctx)
	stop()
	var drainErr error
	if drained != nil {
		drainErr = <-drained
	}
	closeErr := server.Close()
	return errors.Join(pollerErr, drainErr, closeErr, <-finished)
}
