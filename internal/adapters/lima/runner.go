// Package lima runs the first, credential-free fixture in a dedicated Lima guest.
package lima

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

const limaVersion = "2.2.1"
const guestImageDigest = "sha256:1d6bffe64b848468ac97f821d369a4846d983de1800ccf6b5ec8853e85cefc55"
const maxLimaBinaryBytes = 128 * 1024 * 1024

const (
	codeIncompatibleRunner = "incompatible_runner"
	codeSetupRequired      = "setup_required"
)

var (
	instancePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	unitPattern       = regexp.MustCompile(`^factory-[a-f0-9]{64}\.service$`)
	bootPattern       = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	invocationPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
	propertyPattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
)

//go:embed guest.sh
var guestSource string

var guestRecipe = legacyGuestRecipe(guestSource)

//go:embed native.sh
var nativeRecipe string

//go:embed native.py
var nativeResponder string

//go:embed check.py
var candidateCheckSource string

var candidateCheckDefinition = struct {
	Name             string
	Inputs, Expected []int
}{"clamp-percent-v1", []int{-11, 0, 37, 99, 100, 123}, []int{0, 0, 37, 99, 100, 100}}

func CandidateCheckSHA256() string {
	definition, _ := json.Marshal(candidateCheckDefinition)
	return contracts.SHA256(definition)
}

// NativeProfileSHA256 identifies the closed local-response profile.
func NativeProfileSHA256() string {
	return NativeProfileFor(false)
}

// NativeProfileFor identifies the exact shipped native recipe and its selected
// fixture transport. A synthetic gateway pin cannot select the local responder.
func NativeProfileFor(syntheticGateway bool) string {
	content := nativeRecipe + "\x00" + nativeResponder
	if syntheticGateway {
		content += "\x00synthetic-host-gateway-v1"
	}
	return contracts.SHA256([]byte(content))
}

// ReviewedNativeProfileSHA256 pins the distinct one-call Responses recipe.
func ReviewedNativeProfileSHA256() string {
	return contracts.SHA256([]byte(nativeRecipe + "\x00" + nativeResponder + "\x00reviewed-host-gateway-v1"))
}

func nativeProfileFor(synthetic, reviewed, publicTask, funded bool, taskModel string) string {
	if funded {
		return FundedPublicTaskNativeProfileSHA256()
	}
	if publicTask {
		return PublicTaskNativeProfileFor(taskModel)
	}
	if reviewed {
		return ReviewedNativeProfileSHA256()
	}
	return NativeProfileFor(synthetic)
}

// Runner connects only to the named guest in the supplied private Lima state.
// This backend accepts only closed fixture routes.
type Runner struct {
	LimaPath                string
	LimaHome                string
	Instance                string
	NativeProfileSHA256     string
	SyntheticGateway        bool
	ReviewedGateway         bool
	FundedPublicTaskGateway bool
	CredentialBroker        bool
	PublicTaskGateway       bool
	PublicTaskModel         string
	ClaudeFixture           bool
	ClaudeReviewer          bool
	Prepared                *PreparedPayload
	PreparedClaude          *PreparedClaudeReviewer
	CandidateInput          string
	VerificationSource      string
	PythonCheck             *contracts.PythonCLICheck
}

// Identity is the observed host/guest tuple, excluding local paths and auth data.
type Identity struct {
	RunnerID                string `json:"runner_id"`
	BootID                  string `json:"boot_id"`
	LimaVersion             string `json:"lima_version"`
	LimaSHA256              string `json:"lima_sha256"`
	RecipeSHA256            string `json:"recipe_sha256"`
	GuestVersion            string `json:"guest_version"`
	GuestKernel             string `json:"guest_kernel"`
	SystemdVersion          string `json:"systemd_version"`
	GitVersion              string `json:"git_version"`
	CodexVersion            string `json:"codex_version,omitempty"`
	ClaudeVersion           string `json:"claude_version,omitempty"`
	NativeProfileSHA256     string `json:"native_profile_sha256,omitempty"`
	SyntheticGateway        bool   `json:"synthetic_gateway,omitempty"`
	ReviewedGateway         bool   `json:"reviewed_gateway,omitempty"`
	PublicTaskGateway       bool   `json:"public_task_gateway,omitempty"`
	FundedPublicTaskGateway bool   `json:"funded_public_task_gateway,omitempty"`
	CredentialBroker        bool   `json:"credential_broker,omitempty"`
	PublicTaskModel         string `json:"public_task_model,omitempty"`
}

type transport struct {
	path, home, instance, id, binaryDigest     string
	nativeProfile, recipe, startInput          string
	syntheticGateway, reviewedGateway          bool
	pythonCheck                                *contracts.PythonCLICheck
	checkSHA256                                string
	publicTaskGateway, fundedPublicTaskGateway bool
	publicTaskModel                            string
	claude                                     bool
	env                                        []string
}

func (t transport) recipeRunnerID(recipe string) string {
	return "lima-" + contracts.SHA256([]byte(t.home + "\x00" + t.instance + "\x00" + t.binaryDigest + "\x00" + contracts.SHA256([]byte(recipe))))[:32]
}

func (t transport) recoverDriverLaunch(operation, runnerID string) transport {
	if (operation != "observe" && operation != "stop") || runnerID == t.id || t.pythonCheck == nil || t.pythonCheck.Driver == "" {
		return t
	}
	// The old recipe is selected only for an exact, previously pinned launch.
	// Observe and stop do not execute its start-only payload guard.
	legacy := strings.Replace(t.recipe, boundedPythonPayloadGuard, legacyPythonPayloadGuard, 1)
	if t.recipeRunnerID(legacy) == runnerID {
		t.id, t.recipe = runnerID, legacy
	}
	return t
}

// RecoveryIdentity probes the exact older driver recipe for an enrollment
// that was pinned before the bounded guard. It cannot authorize a new start.
func (r Runner) RecoveryIdentity(ctx context.Context, runnerID string) (Identity, error) {
	t, err := r.transport()
	if err != nil {
		return Identity{}, err
	}
	t = t.recoverDriverLaunch("observe", runnerID)
	if t.id != runnerID || t.pythonCheck == nil || t.pythonCheck.Driver == "" {
		return Identity{}, contracts.Reject(contracts.CodeConflict, "runner has no exact legacy driver identity")
	}
	return t.identity(ctx)
}

// ExpectedNativeProfileSHA256 pins the Codex recipe for managed policy checks.
func (i Identity) ExpectedNativeProfileSHA256() string {
	return nativeProfileFor(i.SyntheticGateway, i.ReviewedGateway, i.PublicTaskGateway, i.FundedPublicTaskGateway, i.PublicTaskModel)
}

func (r Runner) ExpectedNativeProfileSHA256() string {
	if pin := r.claudeProfile(); pin != "" {
		return pin
	}
	return nativeProfileFor(r.SyntheticGateway, r.ReviewedGateway, r.PublicTaskGateway, r.FundedPublicTaskGateway, r.PublicTaskModel)
}

// ExpectedNativeRecipeSHA256 identifies the embedded native recipe without inspecting the guest.
func (r Runner) ExpectedNativeRecipeSHA256() string {
	return contracts.SHA256([]byte(nativeWorkerRecipe(r.SyntheticGateway, r.ReviewedGateway, r.PublicTaskGateway,
		r.FundedPublicTaskGateway, r.PublicTaskModel)))
}

func nativeWorkerRecipe(synthetic, reviewed, publicTask, funded bool, model string) string {
	script, responder := nativeRecipe, nativeResponder
	if publicTask || funded {
		script, responder = publicTaskNativeRecipes(model)
	}
	recipe := "native_gateway=" + strconv.FormatBool(synthetic || reviewed || publicTask || funded) + "\n" +
		"native_reviewed_gateway=" + strconv.FormatBool(reviewed || publicTask || funded) + "\n" +
		"native_responder=$(cat <<'FACTORY_OFFLINE_PY'\n" + responder + "FACTORY_OFFLINE_PY\n)\n" + script + "\n" + guestRecipe
	if funded {
		return "# funded-public-task-host-gateway-v1\n" + recipe
	}
	return recipe
}

func (r Runner) transport() (transport, error) {
	if err := r.validateClaudeProfile(); err != nil {
		return transport{}, err
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return transport{}, contracts.Reject(codeIncompatibleRunner, "Lima fixture requires a macOS arm64 host")
	}
	if !filepath.IsAbs(r.LimaPath) || !filepath.IsAbs(r.LimaHome) || !instancePattern.MatchString(r.Instance) {
		return transport{}, contracts.Reject(contracts.CodeInvalid, "supply absolute Lima binary/state paths and a valid instance name")
	}
	path, err := filepath.EvalSymlinks(r.LimaPath)
	if err != nil {
		return transport{}, contracts.Reject(codeSetupRequired, "install and configure the pinned Lima binary")
	}
	binaryDigest, err := executableDigest(path)
	if err != nil {
		return transport{}, err
	}
	home, err := filepath.EvalSymlinks(r.LimaHome)
	if err != nil {
		return transport{}, contracts.Reject(codeSetupRequired, "initialize the disposable Lima state using scripts/worker-lab.sh")
	}
	if err := privateDirectory(home); err != nil {
		return transport{}, err
	}
	hostHome, err := os.UserHomeDir()
	if err != nil {
		return transport{}, contracts.Reject(codeSetupRequired, "cannot resolve the operator home for Lima")
	}
	personal, err := filepath.EvalSymlinks(filepath.Join(hostHome, ".lima"))
	if err != nil {
		personal = filepath.Join(hostHome, ".lima")
	}
	if home == personal || strings.HasPrefix(home, personal+string(filepath.Separator)) {
		return transport{}, contracts.Reject(contracts.CodeInvalid, "use dedicated Lima state outside the personal instance directory")
	}
	for _, file := range []string{"default.yaml", "override.yaml"} {
		if _, err := os.Lstat(filepath.Join(home, "_config", file)); !os.IsNotExist(err) {
			return transport{}, contracts.Reject(contracts.CodeInvalid, "dedicated Lima state must not inherit local template defaults or overrides")
		}
	}
	recipe := guestRecipe
	if r.PythonCheck != nil && (r.NativeProfileSHA256 != "" || r.SyntheticGateway || r.ReviewedGateway || r.PublicTaskGateway || r.FundedPublicTaskGateway) {
		return transport{}, contracts.Reject(contracts.CodeInvalid, "Python CLI check requires a dedicated credential-free runner")
	}
	if !gatewayModesValid(r.SyntheticGateway, r.ReviewedGateway, r.PublicTaskGateway, r.FundedPublicTaskGateway) {
		return transport{}, contracts.Reject(contracts.CodeInvalid, "select exactly one native gateway mode")
	}
	if !publicTaskModelValid(r.PublicTaskGateway, r.FundedPublicTaskGateway, r.PublicTaskModel) {
		return transport{}, contracts.Reject(contracts.CodeInvalid, "public task model differs from its selected gateway")
	}
	syntheticGateway := r.SyntheticGateway && r.NativeProfileSHA256 != ""
	reviewedGateway := r.ReviewedGateway && r.NativeProfileSHA256 != ""
	publicTaskGateway := r.PublicTaskGateway && r.NativeProfileSHA256 != ""
	fundedPublicTaskGateway := r.FundedPublicTaskGateway && r.NativeProfileSHA256 != ""
	if r.ClaudeReviewer {
		recipe = claudeReviewerGuestRecipe()
	} else if r.ClaudeFixture {
		recipe = claudeGuestRecipe()
	} else if r.NativeProfileSHA256 != "" {
		if r.NativeProfileSHA256 != nativeProfileFor(syntheticGateway, reviewedGateway, publicTaskGateway, fundedPublicTaskGateway, r.PublicTaskModel) {
			return transport{}, contracts.Reject(contracts.CodeInvalid, "native smoke profile digest does not match this worker")
		}
		recipe = nativeWorkerRecipe(syntheticGateway, reviewedGateway, publicTaskGateway, fundedPublicTaskGateway, r.PublicTaskModel)
	} else if r.PythonCheck != nil {
		var err error
		recipe, err = renderPythonCheck(r.PythonCheck, recipe)
		if err != nil {
			return transport{}, err
		}
	} else {
		inputs, _ := json.Marshal(candidateCheckDefinition.Inputs)
		recipe = "candidate_check_inputs_b64=" + base64.StdEncoding.EncodeToString(inputs) + "\n" +
			"candidate_check_recipe=$(cat <<'FACTORY_CHECK_PY'\n" + candidateCheckSource + "FACTORY_CHECK_PY\n)\n" + recipe
	}
	t := transport{path: path, home: home, instance: r.Instance, binaryDigest: binaryDigest,
		nativeProfile: r.NativeProfileSHA256, recipe: recipe, syntheticGateway: syntheticGateway, reviewedGateway: reviewedGateway, publicTaskGateway: publicTaskGateway, fundedPublicTaskGateway: fundedPublicTaskGateway, publicTaskModel: r.PublicTaskModel,
		claude: r.ClaudeFixture || r.ClaudeReviewer, pythonCheck: r.PythonCheck, checkSHA256: r.ExpectedCandidateCheckSHA256(),
		env: []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + hostHome, "LIMA_HOME=" + home}}
	t.id = t.recipeRunnerID(recipe)
	return t, nil
}

func executableDigest(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() < 1 || info.Size() > maxLimaBinaryBytes {
		return "", contracts.Reject(contracts.CodeInvalid, "Lima binary must be an executable regular file within the runner size limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", contracts.WithCause(contracts.CodeUnknown, "cannot read the Lima binary identity", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", contracts.Reject(contracts.CodeUnknown, "Lima executable changed while opening")
	}
	h := sha256.New()
	if n, err := io.Copy(h, io.LimitReader(f, maxLimaBinaryBytes+1)); err != nil || n != info.Size() {
		return "", contracts.WithCause(contracts.CodeUnknown, "cannot verify the Lima executable bytes", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func privateDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return contracts.Reject(contracts.CodeInvalid, "Lima state must be a private directory with mode 0700")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return contracts.Reject(contracts.CodeInvalid, "Lima state must be owned by the operator")
	}
	return nil
}

// Identity verifies the exact prepared environment and reports the live boot ID.
func (r Runner) Identity(ctx context.Context) (Identity, error) {
	t, err := r.transport()
	if err != nil {
		return Identity{}, err
	}
	identity, err := t.identity(ctx)
	identity.CredentialBroker = r.CredentialBroker
	return identity, err
}

func (t transport) identity(ctx context.Context) (Identity, error) {
	version, err := t.command(ctx, "", "--version")
	if err != nil || strings.TrimSpace(version) != "limactl version "+limaVersion {
		return Identity{}, contracts.Reject(codeIncompatibleRunner, "pinned Lima "+limaVersion+" is required")
	}
	listing, err := t.command(ctx, "", "list", "--json", t.instance)
	if err != nil {
		return Identity{}, contracts.WithCause(contracts.CodeUnknown, "cannot inspect the disposable Lima guest", err)
	}
	var instance struct {
		Name, Status, VMType, Arch string
		Config                     struct {
			Plain, PropagateProxyEnv                   bool
			Mounts, Networks, PortForwards, CopyToHost []json.RawMessage
			Images                                     []struct{ Arch, Digest string }
			Env                                        map[string]json.RawMessage
			SSH                                        struct{ LoadDotSSHPubKeys, ForwardAgent, ForwardX11, ForwardX11Trusted bool }
			Containerd                                 struct{ System, User bool }
			HostResolver                               struct{ Enabled bool }
		}
	}
	if strings.TrimSpace(listing) == "" {
		return Identity{}, contracts.Reject(codeSetupRequired, "create the disposable Lima guest using scripts/worker-lab.sh")
	}
	if err := json.Unmarshal([]byte(listing), &instance); err != nil || instance.Name != t.instance {
		return Identity{}, contracts.Reject(contracts.CodeUnknown, "Lima did not report the requested instance")
	}
	if instance.Status != "Running" {
		return Identity{}, contracts.Reject(codeSetupRequired, "start the prepared disposable Lima guest")
	}
	if instance.VMType != "vz" || instance.Arch != "aarch64" {
		return Identity{}, contracts.Reject(codeIncompatibleRunner, "the guest must use the VZ arm64 profile")
	}
	c := instance.Config
	if len(c.Images) != 1 || c.Images[0].Arch != "aarch64" || c.Images[0].Digest != guestImageDigest {
		return Identity{}, contracts.Reject(codeIncompatibleRunner, "guest image differs from the pinned arm64 F03 profile")
	}
	if !c.Plain || c.PropagateProxyEnv || c.HostResolver.Enabled || c.Containerd.System || c.Containerd.User ||
		c.SSH.LoadDotSSHPubKeys || c.SSH.ForwardAgent || c.SSH.ForwardX11 || c.SSH.ForwardX11Trusted ||
		len(c.Mounts)+len(c.Networks)+len(c.PortForwards)+len(c.CopyToHost)+len(c.Env) != 0 {
		return Identity{}, contracts.Reject(contracts.CodeInvalid, "guest settings differ from the isolated F03 profile")
	}
	args := []string{"doctor"}
	if t.nativeProfile != "" {
		args = append(args, t.nativeProfile)
	}
	if !t.claude {
		t.recipe = t.startInput + t.recipe
	}
	values, err := t.guest(ctx, args...)
	if err != nil {
		if t.claude {
			return Identity{}, contracts.WithCause(codeSetupRequired, "Claude fixture preflight failed; verify the prepared Lima guest, pinned Claude Code and Python 3", err)
		}
		if t.nativeProfile != "" {
			return Identity{}, contracts.WithCause(codeSetupRequired, "native smoke preflight failed; verify the prepared Lima guest, pinned Codex, Python 3 and clean system settings", err)
		}
		return Identity{}, contracts.WithCause(codeSetupRequired, "guest user, cgroup, mount, or SSH preflight failed; verify the disposable VM setup", err)
	}
	claudeVersion := ""
	if t.claude {
		claudeVersion = contracts.ClaudeSmokeVersion
	}
	if !bootPattern.MatchString(values["boot_id"]) || values["guest"] != "ubuntu-24.04" || values["systemd"] != "255" ||
		values["kernel"] == "" || values["git"] == "" || values["native_profile_sha256"] != t.nativeProfile ||
		values["claude"] != claudeVersion ||
		(values["synthetic_gateway"] == "true") != t.syntheticGateway ||
		(values["reviewed_gateway"] == "true") != (t.reviewedGateway || t.publicTaskGateway || t.fundedPublicTaskGateway) {
		return Identity{}, contracts.Reject(codeIncompatibleRunner, "guest did not report the prepared Ubuntu/systemd tuple")
	}
	return Identity{RunnerID: t.id, BootID: values["boot_id"], LimaVersion: limaVersion, LimaSHA256: t.binaryDigest, RecipeSHA256: contracts.SHA256([]byte(t.recipe)), GuestVersion: values["guest"],
		GuestKernel: values["kernel"], SystemdVersion: values["systemd"], GitVersion: values["git"], CodexVersion: values["codex"], ClaudeVersion: claudeVersion,
		NativeProfileSHA256: t.nativeProfile, SyntheticGateway: t.syntheticGateway, ReviewedGateway: t.reviewedGateway, PublicTaskGateway: t.publicTaskGateway, FundedPublicTaskGateway: t.fundedPublicTaskGateway, PublicTaskModel: t.publicTaskModel}, nil
}

// ValidateLaunchTransport requires a prepared profile and policy pin for the
// relay. The supervisor checks the evaluated grant before dispatch.
func (r Runner) ValidateLaunchTransport(request contracts.LaunchRequest) error {
	if err := r.validateClaudeProfile(); err != nil {
		return err
	}
	if (request.Kind == contracts.KindClaudeSmoke) != r.ClaudeFixture ||
		(request.Kind == contracts.KindClaudeReviewer) != r.ClaudeReviewer ||
		(r.claudeProfile() != "" && request.ProfileSHA256 != r.NativeProfileSHA256) {
		return contracts.Reject(contracts.CodeConflict, "Claude fixture launch requires the exact dedicated runner and profile")
	}
	check := request.Verification
	if r.PythonCheck != nil && (check == nil || check.File != r.PythonCheck.File) ||
		check != nil && (check.CheckSHA256 != r.ExpectedCandidateCheckSHA256() ||
			(r.PythonCheck == nil && check.File != "")) {
		return contracts.Reject(contracts.CodeConflict, "launch differs from the independently configured verifier")
	}
	if !gatewayModesValid(r.SyntheticGateway, r.ReviewedGateway, r.PublicTaskGateway, r.FundedPublicTaskGateway) {
		return contracts.Reject(contracts.CodeConflict, "native gateway modes are mutually exclusive")
	}
	if !publicTaskModelValid(r.PublicTaskGateway, r.FundedPublicTaskGateway, r.PublicTaskModel) ||
		(request.PublicTask != nil && (r.PublicTaskModel != request.PublicTask.Model || r.FundedPublicTaskGateway != request.PublicTask.FundedPublicTask)) {
		return contracts.Reject(contracts.CodeConflict, "model differs from the installed public task gateway")
	}
	if (!r.SyntheticGateway && request.ProfileSHA256 == NativeProfileFor(true)) ||
		(!r.ReviewedGateway && request.ProfileSHA256 == ReviewedNativeProfileSHA256()) ||
		(!r.FundedPublicTaskGateway && request.ProfileSHA256 == FundedPublicTaskNativeProfileSHA256()) ||
		(!r.PublicTaskGateway && (request.ProfileSHA256 == PublicTaskNativeProfileSHA256() ||
			request.ProfileSHA256 == PublicTaskNativeProfileFor(contracts.PublicTaskLunaModel))) {
		return contracts.Reject(contracts.CodeConflict, "gateway profile requires the explicit operator transport selection")
	}
	if (request.Kind == contracts.KindReviewedCodex) != r.ReviewedGateway ||
		(request.Kind == contracts.KindPublicTaskCodex) != (r.PublicTaskGateway || r.FundedPublicTaskGateway) {
		return contracts.Reject(contracts.CodeConflict, "reviewed Responses launch requires the corresponding measured transport")
	}
	if request.CredentialBroker != r.CredentialBroker {
		return contracts.Reject(contracts.CodeConflict, "launch and enrolled worker must agree on broker cancellation")
	}
	if r.FundedPublicTaskGateway {
		if err := request.Validate(); err != nil {
			return err
		}
	}
	if (r.SyntheticGateway || r.ReviewedGateway || r.PublicTaskGateway || r.FundedPublicTaskGateway) && (!contracts.IsNativeKind(request.Kind) || request.Prepared == nil ||
		request.PolicySHA256 == "" || request.ProfileSHA256 != r.ExpectedNativeProfileSHA256() ||
		r.NativeProfileSHA256 != request.ProfileSHA256) {
		return contracts.Reject(contracts.CodeConflict, "gateway requires its pinned prepared profile and managed launch policy")
	}
	return nil
}

func (r Runner) Start(ctx context.Context, launch contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return r.operation(ctx, "start", launch)
}

func (r Runner) Observe(ctx context.Context, launch contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return r.operation(ctx, "observe", launch)
}

func (r Runner) Stop(ctx context.Context, launch contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return r.operation(ctx, "stop", launch)
}

func (r Runner) operation(ctx context.Context, operation string, launch contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	if err := r.ValidateLaunchTransport(launch.Request); err != nil {
		return contracts.RunnerObservation{}, err
	}
	t, err := r.transport()
	if err != nil {
		return contracts.RunnerObservation{}, err
	}
	t = t.recoverDriverLaunch(operation, launch.Request.RunnerID)
	if operation == "start" && r.ClaudeReviewer {
		input, err := r.PreparedClaude.input(launch.Request)
		if err != nil {
			return contracts.RunnerObservation{}, err
		}
		t.startInput = input
	} else if operation == "start" && launch.Request.Prepared != nil {
		if !PreparedModelMatches(launch.Request.Prepared.ConfigSHA256, launch.Request.NativeModel()) {
			return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeConflict, "prepared config differs from the authorized native model")
		}
		input, err := preparedInput(launch.Request.Prepared, r.Prepared)
		if err != nil {
			return contracts.RunnerObservation{}, err
		}
		t.startInput = input
		if task := launch.Request.PublicTask; task != nil {
			t.startInput += "public_task_prompt=" + base64.StdEncoding.EncodeToString([]byte(task.Prompt())) + "\n"
		}
	}
	if operation == "start" && launch.Request.Kind == contracts.KindCandidateEdit {
		if r.CandidateInput != contracts.CandidateFixtureBase {
			return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeConflict, "candidate edit needs the verified synthetic input")
		}
		t.startInput = "candidate_payload=" + base64.StdEncoding.EncodeToString([]byte(r.CandidateInput)) + "\n"
	}
	if check := launch.Request.Verification; check != nil && operation == "start" {
		source := r.VerificationSource
		if contracts.SHA256([]byte(source)) != check.SourceSHA256 || !contracts.ValidCandidateCheckSource(source) {
			return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeConflict, "verification source differs from its approved fixture blob")
		}
		t.startInput = "candidate_check_payload=" + base64.StdEncoding.EncodeToString([]byte(source)) + "\n"
	}
	return t.operation(ctx, operation, launch)
}

func (t transport) operation(ctx context.Context, operation string, launch contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	request := launch.Request
	// A bound launch may use only the measured transport, including its preflight probes.
	if t.id != request.RunnerID {
		return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeConflict, "Lima runner identity differs from the launch")
	}
	if ((contracts.IsNativeKind(request.Kind) || t.claude) && request.ProfileSHA256 != t.nativeProfile) || !unitPattern.MatchString(launch.UnitName) ||
		!bootPattern.MatchString(request.BootID) || !contracts.IsDigest(launch.RequestDigest) ||
		request.FixtureSeconds < 0 || request.FixtureSeconds > 60 || request.OutputLimit < 1 || request.OutputLimit > 65536 ||
		request.Deadline.Unix() < 0 {
		return contracts.RunnerObservation{}, errors.New("invalid or unsupported Lima fixture launch")
	}
	verified, err := request.Invocation()
	if err != nil || verified.RequestDigest != launch.RequestDigest || verified.UnitName != launch.UnitName {
		return contracts.RunnerObservation{}, errors.New("Lima invocation differs from the validated launch contract")
	}
	if operation == "start" {
		if request.PolicySHA256 != "" {
			if launch.Authorization == nil {
				return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeInvalid, "managed Lima launch requires its persisted authorization")
			}
			if err := launch.Authorization.Validate(launch.RequestDigest, request.PolicySHA256); err != nil {
				return contracts.RunnerObservation{}, err
			}
		}
		id, err := t.identity(ctx)
		if err != nil {
			return contracts.RunnerObservation{}, err
		}
		if id.BootID != request.BootID {
			return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeConflict, "live runner boot differs from the launch")
		}
	}
	args := []string{operation, launch.UnitName, request.BootID, launch.RequestDigest,
		strconv.FormatInt(request.Deadline.Unix(), 10), strconv.Itoa(request.FixtureSeconds), strconv.Itoa(request.OutputLimit)}
	if contracts.IsNativeKind(request.Kind) || t.claude {
		args = append(args, t.nativeProfile)
	} else if request.Kind == contracts.KindCandidateEdit {
		if t.nativeProfile != "" {
			return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeConflict, "candidate fixture does not use a native profile")
		}
		args = append(args, "candidate-edit")
	}
	if check := request.Verification; check != nil {
		if t.nativeProfile != "" || check.CheckSHA256 != t.checkSHA256 {
			return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeConflict, "verification requires the exact credential-free check recipe")
		}
		digest, err := contracts.Digest(check)
		if err != nil {
			return contracts.RunnerObservation{}, err
		}
		source := candidateCheckSource
		if t.pythonCheck != nil {
			source = pythonCheckRecipe(t.pythonCheck)
		}
		args = append(args, "candidate-check", digest, check.SourceSHA256, contracts.SHA256([]byte(source)))
	}
	if p := request.Prepared; p != nil {
		if request.Kind == contracts.KindClaudeReviewer {
			if !claudeReviewRevision.MatchString(p.SubjectRevision) {
				return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeInvalid, "review subject revision is not a supported Git object ID")
			}
		} else if _, ok := preparedFixtures[p.SubjectRevision]; !ok {
			return contracts.RunnerObservation{}, contracts.Reject(contracts.CodeConflict, "prepared launch requires the pinned synthetic revision")
		}
		args = append(args, p.ManifestSHA256, p.SubjectRevision, p.ConfigSHA256)
	}
	t.recipe = t.startInput + t.recipe
	values, err := t.guest(ctx, args...)
	if err != nil {
		return contracts.RunnerObservation{}, err
	}
	return observationForCheck(launch, values, time.Now().UTC(), t.pythonCheck)
}

func observation(launch contracts.LaunchInvocation, values map[string]string, now time.Time) (contracts.RunnerObservation, error) {
	return observationForCheck(launch, values, now, nil)
}

func observationForCheck(launch contracts.LaunchInvocation, values map[string]string, now time.Time, definition *contracts.PythonCLICheck) (contracts.RunnerObservation, error) {
	o := contracts.RunnerObservation{Ref: launch.Request.Ref, RequestDigest: launch.RequestDigest, RunnerID: launch.Request.RunnerID,
		BootID: launch.Request.BootID, UnitName: launch.UnitName, State: contracts.LaunchUnknown, ObservedAt: now,
		Output: contracts.OutputSummary{Status: contracts.OutputUnknown}}
	if values["boot_id"] != o.BootID {
		return o, errors.New("guest boot identity changed or is unavailable")
	}
	if values["unit_name"] != o.UnitName || values["request_digest"] != o.RequestDigest {
		return o, errors.New("guest response belongs to a different unit or request")
	}
	invocation := values["invocation_id"]
	if invocation != "" && !invocationPattern.MatchString(invocation) {
		return o, errors.New("guest returned an invalid systemd invocation ID")
	}
	o.InvocationID = invocation
	switch values["state"] {
	case contracts.LaunchUnknown:
		return o, nil
	case contracts.LaunchRunning:
		if invocation == "" {
			return o, errors.New("running unit has no invocation identity")
		}
		o.HeartbeatAt = &now
	case contracts.LaunchExited:
		status, err := strconv.Atoi(values["exit_code"])
		if err != nil || status < 0 || status > 255 || invocation == "" {
			return o, errors.New("exit status or invocation identity unavailable")
		}
		o.ExitCode = &status
		if values["unit_absent"] == "true" && values["cgroup_absent"] == "true" && values["start_fenced"] == "true" {
			o.StopProof = &contracts.StopProof{UnitAbsent: true, CgroupAbsent: true, StartFenced: true}
		}
	case contracts.LaunchStopped:
		if values["unit_absent"] != "true" || values["cgroup_absent"] != "true" || values["start_fenced"] != "true" {
			return o, errors.New("guest stop proof is incomplete")
		}
		o.StopProof = &contracts.StopProof{UnitAbsent: true, CgroupAbsent: true, StartFenced: true}
	default:
		return o, errors.New("guest returned an invalid lifecycle state")
	}
	o.State = values["state"]
	if values["candidate_workspace_absent"] == "true" {
		result, err := base64.StdEncoding.Strict().DecodeString(values["candidate_result_base64"])
		if err != nil || len(result) > len(contracts.CandidateFixtureResult) {
			return o, errors.New("guest returned invalid fixed candidate bytes")
		}
		o.Candidate = &contracts.CandidateObservation{WorkspaceAbsent: true, ResultSHA256: values["candidate_result_sha256"], Result: result}
	} else if values["candidate_workspace_absent"] != "" || values["candidate_result_sha256"] != "" || values["candidate_result_base64"] != "" {
		return o, errors.New("guest returned incomplete candidate workspace evidence")
	}
	encoded, present := values["candidate_check_output"]
	if definition != nil {
		if present {
			return o, errors.New("guest returned legacy observations for a configured Python CLI check")
		}
		present = values["candidate_check_binding"] != ""
	}
	if present {
		var data []byte
		var err error
		limit := 128
		if definition == nil {
			data, err = base64.StdEncoding.Strict().DecodeString(encoded)
		} else {
			limit = contracts.MaxPythonObservation
			chunks := (base64.StdEncoding.EncodedLen(limit) + 199) / 200
			data, err = decodeWireChunks(values, "candidate_cli_output_", chunks)
		}
		if err != nil || len(data) > limit {
			return o, errors.New("guest returned malformed candidate observations")
		}
		matches := false
		failureReason := ""
		observed := contracts.SHA256(data)
		if definition == nil {
			matches = matchesCandidateCheck(data)
		} else {
			if definition.SchemaVersion == contracts.PythonCLICheckOutputLimitVersion &&
				(values["output"] != contracts.OutputCaptured || values["truncated"] != "false" ||
					values["stdout_bytes"] != strconv.Itoa(len(data)) || values["stdout_sha256"] != observed) {
				return o, errors.New("Python CLI observations differ from the captured output")
			}
			matches, failureReason, err = classifyPythonCheck(data, definition)
			if err != nil {
				return o, err
			}
		}
		verdict := "failed"
		if matches {
			verdict = "passed"
		}
		o.Verification = &contracts.CandidateCheckResult{BindingSHA256: values["candidate_check_binding"],
			Verdict: verdict, ObservedSHA256: observed, FailureReason: failureReason}
	}
	if contracts.IsNativeKind(launch.Request.Kind) {
		companion := values["companion_invocation_id"]
		absent := values["companion_absent"]
		if (companion != "" && !invocationPattern.MatchString(companion)) || (absent != "true" && absent != "false") {
			return o, errors.New("guest returned ambiguous native companion evidence")
		}
		o.Native = &contracts.NativeObservation{ProfileSHA256: values["profile_sha256"], CompanionUnit: values["companion_unit"],
			CompanionInvocationID: companion, CompanionAbsent: absent == "true"}
		proposal := contracts.IsProposalKind(launch.Request.Kind)
		if launch.Request.Prepared != nil {
			verified := values["prepared_verified"]
			if verified != "true" && verified != "false" {
				return o, errors.New("guest did not report prepared profile verification")
			}
			o.Native.Prepared = &contracts.PreparedProfile{
				ManifestSHA256: values["prepared_manifest"], SubjectRevision: values["prepared_revision"],
				ConfigSHA256: values["prepared_config"],
			}
			o.Native.FilesVerified = verified == "true"
			readback, err := nativeReadback(values, launch.Request.ProfileSHA256 == NativeProfileFor(true) || proposal)
			if err != nil {
				return o, err
			}
			o.Native.EffectiveProfile = readback
		}
		if id := values["native_provider_request_id"]; id != "" {
			if !proposal || o.Native.EffectiveProfile == nil {
				return o, errors.New("unexpected reviewed provider result")
			}
			artifact, err := decodeWireChunks(values, "native_artifact_", 55)
			if err != nil || len(artifact) < 1 || len(artifact) > contracts.ReviewedArtifactLimit {
				return o, errors.New("missing or oversized reviewed artifact")
			}
			result := &contracts.ProviderResult{Artifact: artifact, RequestID: id, ResponseID: values["native_provider_response_id"],
				Model: values["native_provider_model"], ArtifactSHA256: values["native_provider_artifact"]}
			input, output := values["native_provider_input"], values["native_provider_output"]
			if input != "" || output != "" {
				i, iErr := strconv.Atoi(input)
				u, uErr := strconv.Atoi(output)
				if iErr != nil || uErr != nil {
					return o, errors.New("incomplete provider usage")
				}
				result.Usage = &contracts.ProviderUsage{InputTokens: i, OutputTokens: u}
				for key, target := range map[string]**int{"native_provider_cached": &result.Usage.CachedTokens,
					"native_provider_reasoning": &result.Usage.ReasoningTokens} {
					if reported := values[key]; reported != "" {
						count, err := strconv.Atoi(reported)
						if err != nil {
							return o, errors.New("malformed provider usage detail")
						}
						*target = &count
					}
				}
			}
			o.Native.ProviderResult = result
		}
		if artifact := values["native_artifact_sha256"]; artifact != "" {
			if proposal || artifact != contracts.SHA256([]byte("FACTORY_SMOKE_OK")) ||
				(o.Native.Prepared != nil && o.Native.EffectiveProfile == nil) {
				return o, errors.New("guest returned an unexpected synthetic artifact or missing effective profile")
			}
			o.Native.Result = &contracts.NativeResult{ArtifactSHA256: artifact, Model: contracts.CodexSmokeModel, UsageSource: "synthetic", InputTokens: 12, OutputTokens: 4}
		}
	}
	switch launch.Request.Kind {
	case contracts.KindClaudeSmoke:
		claude, err := claudeReadback(values)
		if err != nil {
			return o, err
		}
		o.Claude = claude
	case contracts.KindClaudeReviewer:
		claude, err := claudeReviewerReadback(values)
		if err != nil {
			return o, err
		}
		o.Claude = claude
	}
	switch values["output"] {
	case "captured":
		out, e1 := strconv.Atoi(values["stdout_bytes"])
		stderr, e2 := strconv.Atoi(values["stderr_bytes"])
		truncated := values["truncated"]
		if e1 != nil || e2 != nil || (truncated != "true" && truncated != "false") || out < 0 || stderr < 0 || out > launch.Request.OutputLimit ||
			stderr > launch.Request.OutputLimit-out || !contracts.IsDigest(values["stdout_sha256"]) || !contracts.IsDigest(values["stderr_sha256"]) {
			return o, errors.New("guest reported invalid output evidence")
		}
		o.Output = contracts.OutputSummary{Status: contracts.OutputCaptured, StdoutBytes: out, StderrBytes: stderr, Truncated: truncated == "true",
			StdoutSHA256: values["stdout_sha256"], StderrSHA256: values["stderr_sha256"]}
	case "error":
		o.Output.Status = contracts.OutputError
	case "unknown":
	default:
		return o, errors.New("guest returned invalid output state")
	}
	return o, o.Validate(launch)
}

func matchesCandidateCheck(data []byte) bool {
	var observed []*int
	if json.Unmarshal(data, &observed) != nil || len(observed) != len(candidateCheckDefinition.Expected) {
		return false
	}
	for i, value := range observed {
		if value == nil || *value != candidateCheckDefinition.Expected[i] {
			return false
		}
	}
	return true
}

func decodeWireChunks(values map[string]string, prefix string, limit int) ([]byte, error) {
	for key := range values {
		if index, ok := strings.CutPrefix(key, prefix); ok {
			position, err := strconv.Atoi(index)
			if err != nil || position < 0 || position >= limit || strconv.Itoa(position) != index {
				return nil, errors.New("guest result contained an unexpected chunk")
			}
		}
	}
	var encoded strings.Builder
	ended := false
	for part := range limit {
		piece := values[prefix+strconv.Itoa(part)]
		if piece == "" {
			ended = true
			continue
		}
		if ended || len(piece) > 200 {
			return nil, errors.New("guest result exceeded its wire bounds")
		}
		encoded.WriteString(piece)
		ended = len(piece) < 200
	}
	if encoded.Len() == 0 {
		return nil, nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded.String())
	if err != nil {
		return nil, errors.New("guest result base64 was malformed")
	}
	return raw, nil
}

func nativeReadback(values map[string]string, gateway bool) (*contracts.NativeProfileReadback, error) {
	raw, err := decodeWireChunks(values, "prepared_inventory_", 8)
	if err != nil || len(raw) == 0 {
		return nil, err
	}

	var readback contracts.NativeProfileReadback
	if err := jsoninput.Decode(raw, &readback); err != nil ||
		(readback.Route.Authority == "host-gateway") != gateway {
		return nil, errors.New("guest effective profile did not match the selected transport")
	}
	return &readback, nil
}

func (t transport) guest(ctx context.Context, args ...string) (map[string]string, error) {
	// Only the fixed recipe and strictly validated ASCII argv reach remote sh.
	prefix := []string{"shell", "--workdir", "/", t.instance, "sudo", "-n", "/bin/bash", "-s", "--"}
	out, err := t.command(ctx, t.recipe, append(prefix, args...)...)
	if err != nil {
		return nil, err
	}
	values, err := properties(out)
	if err != nil {
		return nil, err
	}
	return values, nil
}

func properties(out string) (map[string]string, error) {
	fields := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || !propertyPattern.MatchString(key) || len(value) > 256 || strings.ContainsAny(value, "\x00\r") {
			return nil, errors.New("guest returned malformed control output")
		}
		if _, exists := fields[key]; exists {
			return nil, errors.New("guest returned conflicting control output")
		}
		fields[key] = value
	}
	return fields, nil
}

func (t transport) command(ctx context.Context, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, t.path, append([]string{"--tty=false"}, args...)...)
	cmd.Env = t.env
	cmd.Dir = t.home
	cmd.Stdin = strings.NewReader(stdin)
	stdout := &boundedBuffer{limit: 128 * 1024}
	stderr := &boundedBuffer{limit: 16 * 1024}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("Lima transport failed: %w", err)
	}
	if stdout.overflow {
		return "", errors.New("Lima control response exceeded its size limit")
	}
	return stdout.data.String(), nil
}

type boundedBuffer struct {
	limit    int
	data     bytes.Buffer
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.data.Len()
	if len(p) > remaining {
		b.overflow = true
	}
	_, _ = b.data.Write(p[:min(remaining, len(p))])
	return len(p), nil
}

var _ io.Writer = (*boundedBuffer)(nil)
