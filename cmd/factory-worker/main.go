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
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

type config struct {
	lima.WorkerConfig
	ManagedGrant *policy.Grant `json:"managed_grant,omitempty"`
}

func (c config) Validate() error {
	if (c.ClaudeFixture || c.ClaudeReviewer) && c.ManagedGrant != nil {
		return contracts.Reject(contracts.CodeInvalid, "Claude fixture does not accept a managed grant")
	}
	return c.WorkerConfig.Validate()
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(stdout, "Usage: factory-worker <doctor|enroll-capacity|inspect|start|status|cancel|import-candidate> --config FILE [--limits FILE | --request FILE | --ref FILE]")
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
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
	var coded *contracts.Error
	if !errors.As(err, &coded) {
		coded = contracts.Reject("error", "worker command failed")
	}
	_ = json.NewEncoder(stderr).Encode(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{coded.Code, coded.Message})
	return 1
}

func execute(ctx context.Context, args []string, help io.Writer) (any, error) {
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	var configFile, requestFile, refFile, limitsFile, enrollmentFile string
	var candidateRoot, candidateEnrollment string
	var preparation preparationFlags
	flags.StringVar(&configFile, "config", "", "Trusted worker configuration JSON")
	switch command {
	case "doctor":
		flags.StringVar(&enrollmentFile, "enrollment", "", "Optional fresh fixture enrollment to bind to this deterministic worker")
	case "enroll-capacity":
		flags.StringVar(&limitsFile, "limits", "", "Operator-approved host and project limits JSON")
	case "start", "inspect", "import-candidate":
		flags.StringVar(&requestFile, "request", "", "Reviewed launch request JSON")
		if command != "import-candidate" {
			flags.StringVar(&preparation.config, "profile-config", "", "Reviewed synthetic profile configuration")
			flags.StringVar(&preparation.request, "context-request", "", "Synthetic context selection")
			flags.StringVar(&preparation.root, "profile-root", "", "Private root of the verified prepared profile")
			flags.StringVar(&preparation.subjectBundle, "subject-bundle", "", "Pinned synthetic subject Git bundle for prepared Codex")
		}
		flags.StringVar(&candidateRoot, "candidate-root", "", "Private root of the prepared synthetic candidate")
		flags.StringVar(&candidateEnrollment, "candidate-enrollment", "", "Reviewed enrollment for the synthetic candidate")
	case "status", "cancel":
		flags.StringVar(&refFile, "ref", "", "Exact scope, run, step, attempt, and launch identity JSON")
	default:
		return nil, contracts.Reject(contracts.CodeInvalid, "unknown worker command")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			fmt.Fprintf(help, "Usage: factory-worker %s [options]\n", command)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 || configFile == "" || ((command == "start" || command == "inspect" || command == "import-candidate") && requestFile == "") ||
		(command == "enroll-capacity" && limitsFile == "") ||
		((command == "status" || command == "cancel") && refFile == "") {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the required file paths; see command --help")
	}
	var cfg config
	if err := jsoninput.Load(configFile, &cfg); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if command == "enroll-capacity" {
		var limits worker.CapacityLimits
		if err := jsoninput.Load(limitsFile, &limits); err != nil {
			return nil, err
		}
		digest, err := limits.Digest()
		if err != nil {
			return nil, err
		}
		if cfg.CapacitySHA256 != "" && cfg.CapacitySHA256 != digest {
			return nil, contracts.Reject(contracts.CodeConflict, "reviewed limits do not match the managed capacity pin")
		}
		if err := worker.EnrollCapacity(ctx, cfg.StateRoot, limits); err != nil {
			return nil, err
		}
		return struct {
			CapacitySHA256 string                `json:"capacity_sha256"`
			Limits         worker.CapacityLimits `json:"limits"`
		}{digest, limits}, nil
	}
	runner := cfg.Runner()
	if command == "doctor" {
		journalID, err := worker.JournalID(cfg.StateRoot)
		if err != nil {
			return nil, err
		}
		identity, err := runner.Identity(ctx)
		if err != nil {
			return nil, err
		}
		enrollment, err := bindWorkerEnrollment(enrollmentFile, cfg, identity, journalID)
		if err != nil {
			return nil, err
		}
		auth := "unused"
		if !cfg.ClaudeFixture && !cfg.ClaudeReviewer {
			auth = apiAuthStatus()
		}
		return struct {
			SchemaVersion                        int                   `json:"schema_version"`
			FixtureReady                         bool                  `json:"fixture_ready"`
			JournalID                            string                `json:"journal_id"`
			CapacitySHA256                       string                `json:"capacity_sha256,omitempty"`
			Identity                             lima.Identity         `json:"identity"`
			AvailablePolicySHA256                string                `json:"available_policy_sha256"`
			NativeAvailableProfileSHA256         string                `json:"native_available_profile_sha256"`
			ClaudeAvailableProfileSHA256         string                `json:"claude_available_profile_sha256"`
			ClaudeReviewerAvailableProfileSHA256 string                `json:"claude_reviewer_available_profile_sha256"`
			AvailableCandidateCheckSHA256        string                `json:"available_candidate_check_sha256"`
			APIAuth                              string                `json:"api_auth"`
			LiveRoute                            string                `json:"live_route"`
			WorkerEnrollment                     *contracts.Enrollment `json:"worker_enrollment,omitempty"`
		}{
			SchemaVersion: contracts.Version, FixtureReady: true, JournalID: journalID,
			CapacitySHA256: cfg.CapacitySHA256, Identity: identity, AvailablePolicySHA256: policy.Digest(),
			NativeAvailableProfileSHA256: runner.ExpectedNativeProfileSHA256(), ClaudeAvailableProfileSHA256: lima.ClaudeFixtureProfileSHA256(),
			ClaudeReviewerAvailableProfileSHA256: lima.ClaudeReviewerProfileSHA256(),
			AvailableCandidateCheckSHA256:        runner.ExpectedCandidateCheckSHA256(),
			APIAuth:                              auth, LiveRoute: "unqualified",
			WorkerEnrollment: enrollment,
		}, nil
	}
	service := worker.Service{Root: cfg.StateRoot, Runner: runner, CapacitySHA256: cfg.CapacitySHA256}
	if command == "start" || command == "inspect" || command == "import-candidate" {
		var request contracts.LaunchRequest
		if err := jsoninput.LoadLaunchRequest(requestFile, &request); err != nil {
			return nil, err
		}
		if err := request.Validate(); err != nil {
			return nil, err
		}
		if err := runner.ValidateLaunchTransport(request); err != nil {
			return nil, err
		}
		if command == "import-candidate" {
			if request.Kind != contracts.KindCandidateEdit || candidateRoot == "" || candidateEnrollment == "" {
				return nil, contracts.Reject(contracts.CodeInvalid, "candidate import requires the reviewed request, workspace and enrollment")
			}
			var enrollment contracts.Enrollment
			if err := jsoninput.Load(candidateEnrollment, &enrollment); err != nil {
				return nil, err
			}
			receipt, err := service.StoredReceipt(ctx, request)
			if err != nil {
				return nil, err
			}
			return candidate.ImportWorkerResult(ctx, candidateRoot, enrollment, request, receipt)
		}
		if request.Verification != nil {
			if preparation.present() || cfg.NativeProfileSHA256 != "" || cfg.SyntheticGateway {
				return nil, contracts.Reject(contracts.CodeConflict, "candidate verification requires the credential-free worker")
			}
			if command == "inspect" {
				return prepareVerification(ctx, runner, request, candidateRoot, candidateEnrollment)
			}
			var facts policy.Facts
			service.Prepare = func(ctx context.Context, launch contracts.LaunchRequest) error {
				var err error
				facts, err = prepareVerification(ctx, runner, launch, candidateRoot, candidateEnrollment)
				return err
			}
			if cfg.ManagedGrant != nil {
				service.Authorize = func(ctx context.Context, _ contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
					return launchpolicy.AuthorizeFacts(ctx, *cfg.ManagedGrant, facts)
				}
			}
			return service.Start(ctx, request)
		}
		if request.Kind == contracts.KindClaudeReviewer {
			if candidateRoot != "" || candidateEnrollment != "" {
				return nil, contracts.Reject(contracts.CodeInvalid, "Claude review does not accept candidate inputs")
			}
			if command == "inspect" {
				return preparation.inspectClaudeReview(ctx, runner, request)
			}
			service.Prepare = func(ctx context.Context, launch contracts.LaunchRequest) error {
				prepared, err := preparation.prepareClaudeReview(ctx, launch)
				if err != nil {
					return err
				}
				runner.PreparedClaude = prepared.payload
				return nil
			}
			return service.Start(ctx, request)
		}
		if command == "inspect" {
			if request.Prepared == nil || candidateRoot != "" || candidateEnrollment != "" {
				return nil, contracts.Reject(contracts.CodeInvalid, "inspection requires a prepared managed request")
			}
			launch, err := preparation.prepare(ctx, request)
			if err != nil {
				return nil, err
			}
			identity, err := runner.Identity(ctx)
			if err != nil {
				return nil, err
			}
			return launchpolicy.Inspect(request, launch.manifest, identity, time.Now().UTC())
		}
		var prepared *preparedLaunch
		if request.Kind == contracts.KindCandidateEdit {
			if preparation.present() || cfg.NativeProfileSHA256 != "" || cfg.ManagedGrant != nil {
				return nil, contracts.Reject(contracts.CodeConflict, "candidate fixture requires the credential-free worker without a native profile")
			}
			service.Prepare = func(ctx context.Context, launch contracts.LaunchRequest) error {
				if candidateRoot == "" || candidateEnrollment == "" {
					return contracts.Reject(contracts.CodeInvalid, "fresh candidate edit requires its prepared workspace and enrollment")
				}
				var enrollment contracts.Enrollment
				if err := jsoninput.Load(candidateEnrollment, &enrollment); err != nil {
					return err
				}
				input, err := candidate.WorkerInput(ctx, candidateRoot, enrollment, launch)
				runner.CandidateInput = input
				return err
			}
		} else if candidateRoot != "" || candidateEnrollment != "" {
			return nil, contracts.Reject(contracts.CodeInvalid, "candidate input flags require a candidate edit request")
		} else if request.Prepared != nil || preparation.present() {
			service.Prepare = func(ctx context.Context, launch contracts.LaunchRequest) error {
				var err error
				prepared, err = preparation.prepare(ctx, launch)
				if err != nil {
					return err
				}
				runner.Prepared = prepared.payload
				return nil
			}
		}
		if cfg.ManagedGrant != nil {
			service.Authorize = func(ctx context.Context, launch contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
				if prepared == nil {
					return nil, contracts.Reject(contracts.CodeInvalid, "managed launch requires verified profile inputs")
				}
				identity, err := runner.Identity(ctx)
				if err != nil {
					return nil, err
				}
				return launchpolicy.Authorize(ctx, *cfg.ManagedGrant, launch, prepared.manifest, identity, time.Now().UTC())
			}
		}
		return service.Start(ctx, request)
	}
	var ref contracts.LaunchRef
	if err := jsoninput.Load(refFile, &ref); err != nil {
		return nil, err
	}
	if command == "cancel" {
		return service.Stop(ctx, ref)
	}
	return service.Observe(ctx, ref)
}

func bindWorkerEnrollment(path string, cfg config, identity lima.Identity, journalID string) (*contracts.Enrollment, error) {
	if path == "" {
		return nil, nil
	}
	if cfg.NativeProfileSHA256 != "" || cfg.SyntheticGateway || cfg.ReviewedGateway || cfg.PublicTaskGateway || cfg.FundedPublicTaskGateway || cfg.ManagedGrant != nil {
		return nil, contracts.Reject(contracts.CodeConflict, "native profiles and grants cannot select the deterministic worker")
	}
	if err := worker.ValidateCapacitySelection(cfg.StateRoot, cfg.CapacitySHA256); err != nil {
		return nil, err
	}
	var e contracts.Enrollment
	if err := jsoninput.Load(path, &e); err != nil {
		return nil, err
	}
	if err := e.Validate(time.Now().UTC()); err != nil {
		return nil, err
	}
	if e.Worker != nil {
		return nil, contracts.Reject(contracts.CodeConflict, "worker binding requires a fresh legacy-shaped enrollment")
	}
	e.Worker = &contracts.WorkerTarget{RunnerID: identity.RunnerID, BootID: identity.BootID,
		JournalID: journalID, CapacitySHA256: cfg.CapacitySHA256}
	e.TaskQueue = contracts.ExpectedWorkerTaskQueue(e.EvidenceRoot, e.Scope, *e.Worker)
	return &e, e.Validate(time.Now().UTC())
}

func apiAuthStatus() string {
	if os.Getenv("OPENAI_API_KEY") == "" {
		return "missing"
	}
	return "present_unverified"
}
