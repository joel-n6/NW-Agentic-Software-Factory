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
	"sync"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/broker"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	factorycontext "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

const (
	commandTimeout = 15 * time.Second
	// A summary can use three serial socket calls, each bounded at 12 seconds,
	// followed by local diff rendering.
	reviewSummaryTimeout = 42 * time.Second
)

var credentialStatusLookup = broker.CredentialStatus

var outputSignalGuard struct {
	sync.Mutex
	active int
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Usage: factory <install|release|credential-status|fixture|context|profile|candidate|delivery|operator|draft-preflight|draft-observe|draft-workflow|draft-reconcile|draft-feedback|draft-app-check|branch-create|branch-reconcile|draft-create|doctor|validate|enroll|submit|status|cancel|reconcile|evidence|restore-check> [options]")
		return 0
	}
	limit := commandTimeout
	if len(args) > 1 && args[0] == "operator" {
		switch args[1] {
		case operator.RepairDraft:
			// The socket bounds GitHub and restored history checks separately.
			limit = 37 * time.Second
		case reviewSummaryOperation:
			limit = reviewSummaryTimeout
		}
	}
	if args[0] == "branch-create" {
		// The push covers local bundle restoration, Git transfer and readback.
		limit = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	result, err := execute(ctx, args, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err == nil {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if proof, ok := result.(candidate.ReviewedMergeProof); ok {
			err = writeReviewedMergeProof(ctx, encoder, proof)
		} else if receipt, ok := result.(github.BranchCreation); ok {
			if writeErr := writeBranchReceipt(stdout, receipt); writeErr != nil {
				return writeBranchCommandFailure(writeErr, receipt, true, stderr)
			}
		} else {
			err = encoder.Encode(result)
		}
	}
	if err != nil {
		return reportCommandFailure(args[0], result, err, stdout, stderr)
	}
	return 0
}

func reportCommandFailure(command string, result any, failure error, stdout, stderr io.Writer) int {
	if command == "branch-create" {
		if receipt, ok := result.(github.BranchCreation); ok &&
			(receipt.Reason == "public_recheck_rate_limited" || !receipt.RetryAt.IsZero() ||
				(receipt.AppScope != nil && receipt.AppScope.RevocationStatus == "unconfirmed")) {
			if err := writeBranchReceipt(stdout, receipt); err != nil {
				return writeBranchCommandFailure(failure, receipt, true, stderr)
			}
			return writeBranchCommandFailure(failure, receipt, false, stderr)
		}
	}
	return writeCommandFailure(failure, result, false, stderr)
}

func writeBranchReceipt(stdout io.Writer, receipt github.BranchCreation) error {
	// A closed or stalled stdout pipe must not suppress the cleanup diagnostic.
	data, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeBoundedOutput(stdout, data)
}

func writeBoundedOutput(output io.Writer, data []byte) error {
	outputSignalGuard.Lock()
	if outputSignalGuard.active == 0 {
		signal.Ignore(syscall.SIGPIPE)
	}
	outputSignalGuard.active++
	outputSignalGuard.Unlock()
	done := make(chan error, 1)
	go func() {
		defer func() {
			outputSignalGuard.Lock()
			outputSignalGuard.active--
			if outputSignalGuard.active == 0 {
				signal.Reset(syscall.SIGPIPE)
			}
			outputSignalGuard.Unlock()
		}()
		count, writeErr := output.Write(data)
		if writeErr == nil && count != len(data) {
			writeErr = io.ErrShortWrite
		}
		done <- writeErr
	}()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		// The CLI exits after reporting this failure. A blocked writer cannot be
		// canceled, so keep SIGPIPE ignored until that write ends or the CLI exits.
		return errors.New("output write timed out")
	}
}

func writeCommandFailure(failure error, result any, receiptWriteFailed bool, stderr io.Writer) int {
	return writeCommandFailureWithBound(failure, result, receiptWriteFailed, false, stderr)
}

func writeBranchCommandFailure(failure error, result any, receiptWriteFailed bool, stderr io.Writer) int {
	return writeCommandFailureWithBound(failure, result, receiptWriteFailed, true, stderr)
}

func writeCommandFailureWithBound(failure error, result any, receiptWriteFailed, bound bool, stderr io.Writer) int {
	var coded *contracts.Error
	if !errors.As(failure, &coded) {
		coded = &contracts.Error{Code: "error", Message: failure.Error()}
	}
	message := coded.Message
	if receiptWriteFailed {
		message += "; branch retry receipt delivery to stdout is unconfirmed"
	}
	if receipt, ok := result.(github.BranchCreation); ok && receipt.AppScope != nil &&
		receipt.AppScope.RevocationStatus == "unconfirmed" {
		message += "; App token revocation is unconfirmed"
		if receipt.AppScope.ExpiresAt != nil {
			message += "; token expires at " + receipt.AppScope.ExpiresAt.UTC().Format(time.RFC3339)
		}
	}
	encoded, encodeErr := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{coded.Code, message})
	if encodeErr == nil {
		encoded = append(encoded, '\n')
		if bound {
			_ = writeBoundedOutput(stderr, encoded)
		} else {
			_, _ = stderr.Write(encoded)
		}
	}
	return 1
}

func execute(ctx context.Context, args []string, help io.Writer) (any, error) {
	command := args[0]
	if command == "release" {
		return releaseCommand(ctx, args[1:], help)
	}
	if command == "credential-status" {
		if len(args) != 1 {
			return nil, contracts.Reject(contracts.CodeInvalid, "credential-status takes no arguments")
		}
		return map[string]string{"credential_status": credentialStatusLookup(ctx)}, nil
	}
	installation, release, err := control.PinRunningInstallation(ctx, "factory")
	if err != nil {
		return nil, err
	}
	defer release()
	if command == "profile" {
		return compileProfile(ctx, args[1:], help)
	}
	if command == "candidate" {
		return candidateCommand(ctx, args[1:], help)
	}
	switch command {
	case "draft-create", "branch-create":
		return createPublicationCommand(ctx, command, args[1:], help, os.Stdin, installation)
	case "draft-app-check":
		return draftAppCommand(ctx, args[1:], help, os.Stdin)
	case "draft-observe", "draft-preflight", "draft-workflow", "draft-reconcile", "branch-reconcile":
		return draftCommand(ctx, command, args[1:], help)
	}
	if command == "delivery" {
		return deliveryPlanCommand(ctx, args[1:], help)
	}
	if command == "operator" {
		return operatorCommand(ctx, args[1:], help)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {} // Report parse failures as JSON without usage text.

	var opts fixture.Options
	var installRoot, installDaemon string
	var enrollmentFile, receiptFile, manifestFile, checkpointFile, candidateRoot string
	var contextConfigFile, contextRequestFile, draftTargetFile string
	var draftReviews bool
	switch command {
	case "context":
		flags.StringVar(&contextConfigFile, "config", "", "Operator-reviewed role, Git pins, source paths, and read grants JSON")
		flags.StringVar(&contextRequestFile, "request", "", "Context query and source selection JSON")
	case "install":
		flags.StringVar(&installRoot, "root", "", "Existing empty owner-only installation directory")
		flags.StringVar(&installDaemon, "factoryd", "", "Absolute trusted factoryd executable from the same release")
	case "fixture":
		flags.StringVar(&opts.Directory, "dir", "", "Absolute path to a new or empty directory outside Git checkouts")
		flags.StringVar(&opts.ObjectFormat, "object-format", "", "Git object format: sha1 or sha256 (default: current checkout or sha256)")
		flags.StringVar(&opts.ProjectMode, "project-mode", "shared", "Place repositories in a shared project or separate projects")
		flags.IntVar(&opts.Port, "port", fixture.DefaultPort, "Loopback Temporal port")
	case "doctor":
		flags.StringVar(&enrollmentFile, "enrollment", "", "Path to the enrollment JSON")
	case "validate", "enroll", "submit", "status", "cancel", "reconcile", "evidence", "restore-check", "draft-feedback":
		if command == "draft-feedback" {
			flags.StringVar(&draftTargetFile, "target", "", "Operator-reviewed existing draft and check identity JSON")
			flags.BoolVar(&draftReviews, "reviews", false, "Also observe public reviews for the verified draft candidate")
		}
		if command == "restore-check" || command == "draft-feedback" {
			flags.StringVar(&checkpointFile, "checkpoint", "", "Saved successful status from an independent recovery record")
			flags.StringVar(&candidateRoot, "candidate-root", "", "Absolute managed snapshot root for delivery restores")
		}
		flags.StringVar(&enrollmentFile, "enrollment", "", "Path to the enrollment JSON")
		if command != "validate" {
			flags.StringVar(&receiptFile, "receipt", "", "Path to the enrollment receipt JSON")
		}
		if command != "enroll" {
			flags.StringVar(&manifestFile, "manifest", "", "Path to the task manifest JSON")
		}
	default:
		return nil, contracts.Reject(contracts.CodeInvalid, fmt.Sprintf("unknown command %q", command))
	}

	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			fmt.Fprintf(help, "Usage: factory %s [options]\n", command)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 {
		return nil, contracts.Reject(contracts.CodeInvalid, "unexpected positional arguments")
	}
	if command == "context" {
		if contextConfigFile == "" || contextRequestFile == "" {
			return nil, contracts.Reject(contracts.CodeInvalid, "supply --config and --request; see factory context --help")
		}
		var cfg factorycontext.Config
		if err := jsoninput.Load(contextConfigFile, &cfg); err != nil {
			return nil, err
		}
		var req factorycontext.Request
		if err := jsoninput.Load(contextRequestFile, &req); err != nil {
			return nil, err
		}
		return factorycontext.Assemble(ctx, cfg, req)
	}
	if command == "install" {
		if installation != nil {
			return nil, contracts.Reject(contracts.CodeConflict, "use the standalone release binary to initialize a separate installation")
		}
		return control.Install(ctx, installRoot, installDaemon)
	}
	if command == "fixture" {
		return fixture.Create(ctx, opts)
	}

	if command == "doctor" {
		if enrollmentFile == "" {
			return nil, contracts.Reject(contracts.CodeInvalid, "supply the enrollment path; see factory doctor --help")
		}
		enrollment, err := control.LoadEnrollment(enrollmentFile)
		if err != nil {
			return nil, err
		}
		return control.DoctorInstalled(ctx, enrollment, installation)
	}

	if enrollmentFile == "" || (command != "validate" && receiptFile == "") || (command != "enroll" && manifestFile == "") {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply all required file paths; see factory "+command+" --help")
	}
	enrollment, err := control.LoadEnrollment(enrollmentFile)
	if err != nil {
		return nil, err
	}
	var manifest contracts.Manifest
	if command != "enroll" {
		manifest, err = control.LoadManifest(manifestFile)
		if err != nil {
			return nil, err
		}
	}
	now := time.Now()
	switch command {
	case "validate", "submit":
		if err := manifest.Validate(enrollment, now); err != nil {
			return nil, err
		}
	case "enroll":
		if err := enrollment.Validate(now); err != nil {
			return nil, err
		}
	case "restore-check", "draft-feedback":
		if command == "draft-feedback" && (!manifest.DeliverCandidate || draftTargetFile == "" || checkpointFile == "") {
			return nil, contracts.Reject(contracts.CodeInvalid, "draft feedback requires a completed delivery, --target and --checkpoint")
		}
		if err := control.ValidateRestoreRoute(enrollment, manifest, candidateRoot); err != nil {
			return nil, err
		}
	case "status", "cancel", "reconcile", "evidence":
		if err := manifest.Validate(enrollment, manifest.IssuedAt); err != nil {
			return nil, err
		}
	}
	if command == "validate" {
		if err := control.ValidateForInstallation(ctx, enrollment, installation); err != nil {
			return nil, err
		}
		return struct {
			Valid bool `json:"valid"`
		}{true}, nil
	}

	var receipt contracts.EnrollmentReceipt
	if command != "enroll" {
		receipt, err = control.LoadReceipt(receiptFile)
		if errors.Is(err, os.ErrNotExist) {
			return nil, contracts.Reject(contracts.CodeMissingLineage, "enrollment receipt is missing")
		}
		if err != nil {
			return nil, err
		}
	}
	controller, err := control.OpenInstalled(ctx, enrollment, installation, command == "enroll")
	if err != nil {
		return nil, err
	}
	defer controller.Close()
	if command == "enroll" {
		return controller.Init(ctx, receiptFile)
	}
	switch command {
	case "restore-check", "draft-feedback":
		var saved contracts.Admission
		if err := jsoninput.Load(checkpointFile, &saved); err != nil {
			return nil, err
		}
		confirmed, err := controller.CheckRestore(ctx, receipt, manifest, saved, candidateRoot)
		if err != nil || command == "restore-check" {
			return confirmed, err
		}
		return draftFeedback(ctx, enrollment, confirmed, draftTargetFile, draftReviews)
	case "submit":
		return controller.Submit(ctx, receipt, manifest)
	case "status":
		return controller.Status(ctx, receipt, manifest)
	case "cancel", "reconcile":
		if manifest.DeliverCandidate {
			return controller.SignalDelivery(ctx, receipt, manifest, command)
		}
		return controller.SignalProcess(ctx, receipt, manifest, command == "cancel")
	case "evidence":
		return controller.Evidence(ctx, receipt, manifest)
	default:
		panic("unreachable command")
	}
}
