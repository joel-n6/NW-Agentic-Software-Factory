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
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/dashboard"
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
	ctx, stop := signal.NotifyContext(context.Background(), commandSignals(os.Args[1:])...)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func commandSignals(args []string) []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	// The console must stop any vendor sign-in it started when its terminal
	// closes; the harness runs in its own process group and would otherwise
	// outlive it.
	if isArchiveVerificationCommand(args) || len(args) > 0 && args[0] == "gui" {
		signals = append(signals, syscall.SIGHUP)
	}
	return signals
}

func isArchiveVerificationCommand(args []string) bool {
	if len(args) < 2 || args[0] != "release" {
		return false
	}
	switch args[1] {
	case "verify-archive", "verify-build", "plan-activation", "plan-publication", "authorize-publication":
		return true
	default:
		return false
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Usage: factory <gui|settings|providers|install|release|credential-status|fixture|context|profile|candidate|delivery|operator|draft-preflight|draft-observe|draft-workflow|draft-reconcile|draft-feedback|draft-app-check|branch-preflight|branch-create|branch-reconcile|draft-create|doctor|validate|validate-epoch|enroll|submit|status|cancel|reconcile|evidence|restore-check> [options]")
		return 0
	}
	if args[0] == "validate-epoch" {
		if len(args) != 4 {
			fmt.Fprintln(stderr, "Usage: factory validate-epoch EPOCH_ID ISSUED_UTC EXPIRES_UTC")
			return 2
		}
		issued, startErr := time.Parse(time.RFC3339, args[2])
		expires, endErr := time.Parse(time.RFC3339, args[3])
		if startErr != nil || endErr != nil {
			fmt.Fprintln(stderr, "expected RFC3339 timestamps")
			return 2
		}
		if err := contracts.ValidateEpoch(args[1], issued, expires, time.Now().UTC()); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintln(stdout, "epoch valid")
		return 0
	}
	if args[0] == "gui" {
		flags := flag.NewFlagSet("gui", flag.ContinueOnError)
		flags.SetOutput(stderr)
		demo := flags.Bool("demo", false, "Use synthetic sample runs")
		controls := flags.Bool("run-controls", false, "Enable owner controls during an enrolled trial publication")
		notices := flags.Bool("startup-notices", false, "Show notices from the installed unattended service")
		var settings string
		flags.StringVar(&settings, "settings", "", "Absolute owner-only factory settings directory")
		flags.StringVar(&settings, "provider-settings", "", "Alias for --settings")
		var sockets, evidenceManifests, deliveryPreviews []string
		flags.Func("socket", "Absolute owner socket path, repeat for multiple repositories", func(value string) error {
			sockets = append(sockets, value)
			return nil
		})
		addEvidence := func(value string) error {
			evidenceManifests = append(evidenceManifests, value)
			return nil
		}
		flags.Func("evidence-manifest", "Local manifest to enable browser evidence, repeat for multiple tasks", addEvidence)
		flags.Func("review-manifest", "Alias for --evidence-manifest", addEvidence)
		flags.Func("delivery-preview", "Private delivery preview record, repeat for multiple tasks", func(value string) error {
			deliveryPreviews = append(deliveryPreviews, value)
			return nil
		})
		if err := flags.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 1
		}
		if flags.NArg() != 0 {
			fmt.Fprintln(stderr, "Use factory gui --demo, --settings DIR, or --socket PATH.")
			return 1
		}
		reader, err := consoleEvidenceReaders(evidenceManifests, *demo)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		preview, err := consolePreviewReader(deliveryPreviews, *demo)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		var notice dashboard.StartupNoticeSource
		if *controls && !*notices {
			fmt.Fprintln(stderr, "Run controls require --startup-notices.")
			return 1
		}
		if *notices {
			if *demo {
				fmt.Fprintln(stderr, "Startup notices require a live console.")
				return 1
			}
			endpoint, err := operator.OpenNoticeEndpoint()
			if err != nil || os.Getuid() != int(endpoint.Binding().OperatorUID) || os.Geteuid() != os.Getuid() {
				fmt.Fprintln(stderr, "Startup notices require the installed operator account and binding.")
				return 1
			}
			notice = dashboard.StartupNoticeSource{Binding: endpoint.Binding(), Lookup: endpoint.Lookup, Claim: endpoint.Claim}
			if *controls {
				notice.Control = endpoint.ControlRun
			}
		}
		if err := dashboard.ServeWithStartupNotice(ctx, sockets, *demo, settings, reader, preview, notice, stdout); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	limit := commandTimeout
	verifyArchive := isArchiveVerificationCommand(args)
	if verifyArchive {
		limit = 3 * time.Minute
	}
	watch := len(args) > 1 && args[0] == "release" && args[1] == "watch"
	if len(args) > 1 && args[0] == "release" && args[1] == "plan-review-checks" {
		// The review gate reads GitHub both before and after local verification.
		limit = 35 * time.Second
	}
	if len(args) > 1 && args[0] == "release" && args[1] == "publish-review-check" {
		limit = 80 * time.Second
	}
	if len(args) > 1 && args[0] == "release" {
		switch args[1] {
		case "self-development-evidence":
			limit = 2 * time.Minute
		case "merge-protection-status":
			limit = 40 * time.Second
		case "merge-review-gate":
			limit = 55 * time.Second
		case "plan-candidate-selection", "select-candidate", "plan-build":
			limit = 65 * time.Second
		case "dispatch-build":
			limit = 2 * time.Minute
		case "plan-preview-draft":
			limit = 40 * time.Second
		case "stage-preview":
			// Budget both remote prechecks and the bounded draft effect.
			limit = 80 * time.Second
		case "promote-preview":
			limit = time.Minute
		case "upload-preview-asset":
			limit = 4 * time.Minute
		}
	}
	if len(args) > 1 && args[0] == "operator" {
		switch args[1] {
		case operator.RepairDraft:
			// The socket bounds GitHub and restored history checks separately.
			limit = 37 * time.Second
		case reviewSummaryOperation:
			limit = reviewSummaryTimeout
		}
	}
	if args[0] == "branch-create" || args[0] == "branch-preflight" {
		// The push covers local bundle restoration, Git transfer and readback.
		limit = 90 * time.Second
	}
	var result any
	var err error
	if watch {
		err = releaseWatch(ctx, args[2:], stdout)
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
		result, err = execute(ctx, args, stdout)
	}
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err == nil && !watch {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if proof, ok := result.(candidate.ReviewedMergeProof); ok {
			err = writeReviewedMergeProof(ctx, encoder, proof)
		} else if receipt, ok := result.(github.BranchCreation); ok {
			if writeErr := writeBranchReceipt(stdout, receipt); writeErr != nil {
				return writeBranchCommandFailure(writeErr, receipt, true, stderr)
			}
		} else if receipt, ok := result.(github.VerifiedCandidateArchive); ok {
			err = writeVerifiedCandidateArchive(ctx, encoder, receipt)
		} else {
			err = encoder.Encode(result)
		}
	}
	if err != nil {
		if len(args) > 0 && args[0] == "branch-create" {
			return reportCommandFailure(args[0], result, err, stdout, stderr)
		}
		var coded *contracts.Error
		if !errors.As(err, &coded) {
			coded = &contracts.Error{Code: "error", Message: err.Error()}
		}
		diagnostic := struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{coded.Code, coded.Message}
		encoder := json.NewEncoder(stderr)
		if verifyArchive {
			// Give the outcome a short write window even after cancellation.
			// A stalled combined pipe cannot hold process shutdown indefinitely.
			diagnosticCtx, stopDiagnostic := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			_ = encodeWithContext(diagnosticCtx, encoder, diagnostic)
			stopDiagnostic()
		} else {
			_ = encoder.Encode(diagnostic)
		}
		return 1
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
	if command == "settings" || command == "providers" {
		return providerCommand(ctx, args[1:], help)
	}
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
	case "draft-create", "branch-create", "branch-preflight":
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
	var feedback draftFeedbackOptions
	var criteriaFile, criteriaConfig, reviewedInputs string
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
		if command == "submit" {
			flags.StringVar(&criteriaFile, "criteria", "", "Owner checklist used for the reviewed pre-run")
			flags.StringVar(&criteriaConfig, "delivery-config", "", "Delivery config for the reviewed checklist")
			flags.StringVar(&reviewedInputs, "reviewed-inputs-sha256", "", "Independent criteria.inputs_sha256 from the reviewed pre-run")
		}
		if command == "draft-feedback" {
			feedback.reads = reviewReadFlags(flags)
			flags.StringVar(&feedback.workflows, "workflow-pair", "", "File with reviewed push and pull_request run pins")
			flags.StringVar(&feedback.workflowsDigest, "workflow-pair-sha256", "", "Reviewed SHA-256 of the workflow pair file")
			flags.StringVar(&feedback.intent, "intent", "", "Original reviewed publication intent for read-only recovery")
			flags.StringVar(&feedback.digest, "intent-sha256", "", "Reviewed SHA-256 of the intent file")
			flags.StringVar(&draftTargetFile, "target", "", "Reviewed target with CI deadline (omit both PR IDs only for intent discovery)")
			flags.BoolVar(&feedback.reviews, "reviews", false, "Also observe public reviews for the verified draft candidate")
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
	if command == "submit" {
		// Even an explicitly empty flag opts into the check.
		requested := false
		flags.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "criteria", "delivery-config", "reviewed-inputs-sha256":
				requested = true
			}
		})
		if requested && (criteriaFile == "" || criteriaConfig == "" || !contracts.IsDigest(reviewedInputs)) {
			return nil, contracts.Reject(contracts.CodeInvalid, "checked submission requires --criteria, --delivery-config and --reviewed-inputs-sha256 together")
		}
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
		if command == "draft-feedback" && (!manifest.DeliverCandidate || (draftTargetFile == "" && feedback.intent == "") || (feedback.intent == "") != (feedback.digest == "") || checkpointFile == "") {
			return nil, contracts.Reject(contracts.CodeInvalid, "draft feedback requires a completed delivery, --checkpoint and a target or pinned intent")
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
		return feedback.read(ctx, enrollment, confirmed, receipt.InstallationID != "", draftTargetFile)
	case "submit":
		if criteriaFile != "" {
			var cfg control.ClampDeliveryConfig
			var criteria control.TaskCriteria
			if err := jsoninput.Load(criteriaConfig, &cfg); err != nil {
				return nil, err
			}
			if err := jsoninput.Load(criteriaFile, &criteria); err != nil {
				return nil, err
			}
			if err := control.RecheckTaskCriteria(ctx, enrollment, cfg, manifest, criteria, reviewedInputs); err != nil {
				return nil, err
			}
		}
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
