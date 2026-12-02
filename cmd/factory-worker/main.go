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
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

type config struct {
	SchemaVersion       int           `json:"schema_version"`
	StateRoot           string        `json:"state_root"`
	LimaPath            string        `json:"lima_path"`
	LimaHome            string        `json:"lima_home"`
	Instance            string        `json:"instance"`
	NativeProfileSHA256 string        `json:"native_profile_sha256,omitempty"`
	CapacitySHA256      string        `json:"capacity_sha256,omitempty"`
	ManagedGrant        *policy.Grant `json:"managed_grant,omitempty"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(stdout, "Usage: factory-worker <doctor|enroll-capacity|inspect|start|status|cancel> --config FILE [--limits FILE | --request FILE | --ref FILE]")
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
	var configFile, requestFile, refFile, limitsFile string
	var preparation preparationFlags
	flags.StringVar(&configFile, "config", "", "Trusted worker configuration JSON")
	switch command {
	case "doctor":
	case "enroll-capacity":
		flags.StringVar(&limitsFile, "limits", "", "Operator-approved host and project limits JSON")
	case "start", "inspect":
		flags.StringVar(&requestFile, "request", "", "Reviewed launch request JSON")
		flags.StringVar(&preparation.config, "profile-config", "", "Reviewed synthetic profile configuration")
		flags.StringVar(&preparation.request, "context-request", "", "Synthetic context selection")
		flags.StringVar(&preparation.root, "profile-root", "", "Private root of the verified prepared profile")
		flags.StringVar(&preparation.subjectBundle, "subject-bundle", "", "Pinned synthetic subject Git bundle")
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
	if flags.NArg() != 0 || configFile == "" || ((command == "start" || command == "inspect") && requestFile == "") ||
		(command == "enroll-capacity" && limitsFile == "") ||
		((command == "status" || command == "cancel") && refFile == "") {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the required file paths; see command --help")
	}
	var cfg config
	if err := jsoninput.Load(configFile, &cfg); err != nil {
		return nil, err
	}
	if cfg.SchemaVersion != contracts.Version || !filepath.IsAbs(cfg.StateRoot) ||
		!filepath.IsAbs(cfg.LimaPath) || !filepath.IsAbs(cfg.LimaHome) || cfg.Instance == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "worker config requires version 1, absolute paths, and an instance")
	}
	if err := separateStateRoots(cfg.StateRoot, cfg.LimaHome); err != nil {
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
	runner := &lima.Runner{LimaPath: cfg.LimaPath, LimaHome: cfg.LimaHome, Instance: cfg.Instance, NativeProfileSHA256: cfg.NativeProfileSHA256}
	if command == "doctor" {
		if err := worker.ValidateRoot(cfg.StateRoot); err != nil {
			return nil, err
		}
		identity, err := runner.Identity(ctx)
		if err != nil {
			return nil, err
		}
		return struct {
			SchemaVersion                int           `json:"schema_version"`
			FixtureReady                 bool          `json:"fixture_ready"`
			Identity                     lima.Identity `json:"identity"`
			AvailablePolicySHA256        string        `json:"available_policy_sha256"`
			NativeAvailableProfileSHA256 string        `json:"native_available_profile_sha256"`
			APIAuth                      string        `json:"api_auth"`
			LiveRoute                    string        `json:"live_route"`
		}{contracts.Version, true, identity, policy.Digest(), lima.NativeProfileSHA256(), apiAuthStatus(), "unqualified"}, nil
	}
	service := worker.Service{Root: cfg.StateRoot, Runner: runner, CapacitySHA256: cfg.CapacitySHA256}
	if command == "start" || command == "inspect" {
		var request contracts.LaunchRequest
		if err := jsoninput.Load(requestFile, &request); err != nil {
			return nil, err
		}
		if err := request.Validate(); err != nil {
			return nil, err
		}
		if command == "inspect" {
			if request.Prepared == nil {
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
		if request.Prepared != nil || preparation.present() {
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

func separateStateRoots(state, limaHome string) error {
	for _, path := range []*string{&state, &limaHome} {
		if canonical, err := filepath.EvalSymlinks(*path); err == nil {
			*path = canonical
		}
	}
	for _, pair := range [][2]string{{state, limaHome}, {limaHome, state}} {
		rel, err := filepath.Rel(pair[0], pair[1])
		if err == nil && filepath.IsLocal(rel) {
			return contracts.Reject(contracts.CodeInvalid, "host journal and Lima state must be separate directories, with neither containing the other")
		}
	}
	return nil
}

func apiAuthStatus() string {
	if os.Getenv("OPENAI_API_KEY") == "" {
		return "missing"
	}
	return "present_unverified"
}
