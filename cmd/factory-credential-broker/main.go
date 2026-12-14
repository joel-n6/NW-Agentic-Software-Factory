// Command factory-credential-broker runs the macOS OpenAI gateway in its own login account.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokertransport"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokervault"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const (
	account       = "nwfactorybroker"
	base          = "/Library/Application Support/NW Agentic Software Factory/Broker"
	guardPath     = "/private/var/db/nw-agentic-factory-broker"
	socketName    = "gateway.sock"
	controlName   = "control.sock"
	readinessName = "readiness.sock"
	maxPlanBytes  = 1 << 20
	usage         = "usage: factory-credential-broker enroll | init LIMIT_MICRO_USD | unit < request.json | route PEER_IPV4 | approve PLAN_SHA256 < plan.json | revoke REF_SHA256 < ref.json | serve"
)

func main() {
	if err := runCommand(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runCommand(args []string) error {
	ctx := context.Background()
	// Only these commands need to restore state during shutdown. In particular,
	// unit, approve and revoke may block on stdin and keep the OS signal defaults.
	if len(args) == 1 && (args[0] == "serve" || args[0] == "serve-system" || args[0] == "enroll") {
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		return run(ctx, args)
	}
	return run(ctx, args)
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "unit" && len(args) == 1 {
		return printWorkerUnit(os.Stdin, os.Stdout)
	}
	if (args[0] == "provision-system" || args[0] == "provision-system-replace") && len(args) == 2 {
		return provisionSystemKeychain(args[1], args[0] == "provision-system-replace")
	}
	if (args[0] == "provision-system-worker" || args[0] == "provision-system-replace-worker") && len(args) == 2 {
		return provisionSystemWorker(args[1], os.Stdin, os.Stdout, args[0] == "provision-system-replace-worker")
	}
	if args[0] == "remove-system" && len(args) == 1 {
		return removeSystemKeychain()
	}
	if args[0] == "remove-system-worker" && len(args) == 1 {
		return removeSystemWorker(os.Stdout)
	}
	if args[0] == "route" && len(args) == 2 {
		ip, err := netip.ParseAddr(args[1])
		if err != nil || !brokerpolicy.PublicIPv4(ip) || ip.String() != args[1] {
			return errors.New("expected a canonical public IPv4 peer")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{
			"host_route_sha256": brokerpolicy.RouteSHA256(args[1]), "tls_peer_policy_sha256": brokerpolicy.TLSPolicySHA256(),
		})
	}
	if args[0] == "readiness-worker" && len(args) == 2 {
		if err := installedReadinessAccount(); err != nil {
			return err
		}
		if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
			return errors.New("cannot disable credential readiness core dumps")
		}
		system, err := systemKeychainMode(base)
		if err != nil {
			return err
		}
		if args[1] != "system" && args[1] != "login" ||
			(args[1] == "system") != system {
			return errors.New("selected Keychain vault changed since broker startup")
		}
		read := brokervault.Read
		if system {
			read = brokervault.ReadSystem
		}
		key, err := read()
		readable := err == nil && len(key) > 0
		clear(key)
		if !readable {
			return errors.New("Keychain item is unavailable")
		}
		_, err = os.Stdout.Write([]byte{1})
		return err
	}
	if args[0] == "inspect-upgrade" && len(args) == 1 {
		return inspectUpgrade(ctx, 0)
	}
	if args[0] == "inspect-remount" && len(args) == 2 {
		previous, err := strconv.ParseUint(args[1], 10, 32)
		if err != nil || previous == 0 {
			return errors.New("supply the independently recorded previous device")
		}
		return inspectUpgrade(ctx, uint32(previous))
	}
	if err := installedAccount(); err != nil {
		return err
	}
	unix.Umask(0077)
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return errors.New("cannot disable core dumps")
	}
	controllerUID, err := enrolledController(base, os.Geteuid())
	if err != nil {
		return err
	}
	systemKeychain, err := systemKeychainMode(base)
	if err != nil {
		return err
	}
	migration, err := installedMigration(base)
	if err != nil {
		return err
	}
	if migration != nil && !systemKeychain {
		return errors.New("migration requires System Keychain")
	}
	if args[0] == "revoke" && len(args) == 2 {
		ref, err := readRevocation(os.Stdin, args[1])
		if err != nil {
			return err
		}
		policy, err := installedPolicy(ctx, controllerUID, migration)
		if err != nil {
			return err
		}
		return policy.Revoke(ctx, ref)
	}
	if err := requireSystemModeForBootService(
		filepath.Join(base, launchAgentName), systemKeychain); err != nil {
		return err
	}
	if args[0] == "serve-system" && (len(args) != 1 || !systemKeychain) {
		return errors.New("system service requires the administrator-selected System Keychain vault")
	}
	readKey := brokervault.Read
	if systemKeychain {
		readKey = brokervault.ReadSystem
	}
	readiness := newBoundedReadinessHandler(ctx, systemKeychain)
	state := filepath.Join(base, "state")
	openPolicy := func() (*brokerpolicy.Policy, error) {
		return installedPolicy(ctx, controllerUID, migration)
	}
	switch {
	case args[0] == "init" && len(args) == 2:
		cap, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || cap <= 0 {
			return errors.New("a positive budget in integer micro-USD is required")
		}
		if migration != nil {
			return errors.New("cannot initialize migrated funding")
		}
		return brokerpolicy.InitializeAPFS(state, guardPath, cap)
	case args[0] == "enroll" && len(args) == 1:
		if systemKeychain {
			return errors.New("System Keychain enrollment requires the administrator-approved native enrollment flow")
		}
		return brokervault.Enroll(ctx)
	case (args[0] == "serve" || args[0] == "serve-system") && len(args) == 1:
		policy, err := openPolicy()
		if err != nil && (migration != nil || !systemKeychain || !emptyPolicyDirectories(state, guardPath)) {
			return err
		}
		dir := filepath.Join(base, "run", strconv.FormatUint(uint64(controllerUID), 10))
		if err := isolateControllerDirectory(dir, controllerUID); err != nil {
			return err
		}
		if policy == nil {
			return serve(ctx, dir, controllerUID, noSpendingPolicy, noSpendingPolicy, readiness)
		}
		return serve(ctx, dir, controllerUID, brokertransport.New(policy.Authorize, brokerPeerUID, readKey, func(f brokertransport.Failure) {
			brokervault.LogProviderFailure(f.String())
		}),
			budgetControl(policy, revocations(policy.RevokeForController, policy.CloseUndispatchedForController)),
			readiness)
	case args[0] == "approve" && len(args) == 2:
		grants, err := readPlan(os.Stdin, args[1])
		if err != nil {
			return err
		}
		policy, err := openPolicy()
		if err != nil {
			return err
		}
		key, err := readKey()
		if err != nil {
			return err
		}
		pin := contracts.SHA256(key)
		clear(key)
		for i := range grants {
			if grants[i].ConnectionSHA256 != "" && grants[i].ConnectionSHA256 != pin {
				return errors.New("plan targets a different provider connection")
			}
			grants[i].ConnectionSHA256 = pin
		}
		return policy.ApprovePlan(ctx, grants)
	default:
		return errors.New(usage)
	}
}

func requireSystemModeForBootService(manifestPath string, system bool) error {
	invalid := errors.New("installed broker service and protected Keychain vault mode differ")
	file, err := os.Open(manifestPath)
	if err != nil {
		return invalid
	}
	info, err := file.Stat()
	_ = file.Close()
	if err != nil || info.Size() > 4096 {
		return invalid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "ProgramArguments.1", "raw", "-o", "-", manifestPath)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/var/empty", "LC_ALL=C"}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	result, err := cmd.Output()
	if err != nil || ctx.Err() != nil {
		return invalid
	}
	mode := string(result)
	if mode != "serve\n" && mode != "serve-system\n" || (mode == "serve-system\n") != system {
		return invalid
	}
	return nil
}

// Print the same unit that the sandboxed worker will use, before staging its bearer.
func printWorkerUnit(r io.Reader, w io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(r, maxPlanBytes+1))
	var request contracts.LaunchRequest
	if err != nil || jsoninput.DecodeBounded(data, &request, maxPlanBytes) != nil {
		return errors.New("expected a bounded worker launch request")
	}
	invocation, err := request.Invocation()
	if err != nil {
		return errors.New("invalid worker launch request")
	}
	_, err = fmt.Fprintln(w, invocation.UnitName)
	return err
}

func readPlan(r io.Reader, pin string) ([]brokerpolicy.Grant, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxPlanBytes+1))
	sum := sha256.Sum256(data)
	if err != nil || len(data) > maxPlanBytes || hex.EncodeToString(sum[:]) != pin {
		return nil, errors.New("plan differs from its approved digest or exceeds the size limit")
	}
	var grants []brokerpolicy.Grant
	if err := jsoninput.DecodeBounded(data, &grants, maxPlanBytes); err != nil || len(grants) == 0 {
		return nil, errors.New("expected a nonempty array of exact broker grants")
	}
	return grants, nil
}

func requireCompleteUpgrade(root string) error {
	if _, err := os.Lstat(filepath.Join(root, "upgrade.pending")); !os.IsNotExist(err) {
		return errors.New("broker upgrade incomplete or unconfirmed")
	}
	return nil
}

func installedAccount() error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("the credential broker requires macOS arm64")
	}
	uid := os.Geteuid()
	u, err := user.Lookup(account)
	if err != nil || uid == 0 || uid != os.Getuid() || strconv.Itoa(uid) != u.Uid {
		return errors.New("use the dedicated nwfactorybroker login account")
	}
	binary := filepath.Join(base, "factory-credential-broker")
	exe, err := os.Executable()
	if err != nil || exe != binary {
		return errors.New("use the administrator-installed credential broker")
	}
	if err := requireCompleteUpgrade(base); err != nil {
		return err
	}
	if err := checkProtectedBrokerPaths(base, uid); err != nil {
		return err
	}
	if err := protectedInstallDirectory(filepath.Dir(guardPath)); err != nil {
		return err
	}
	info, err := os.Lstat(guardPath)
	if err != nil || !info.IsDir() || !owned(info, uint64(uid)) || info.Mode().Perm() != 0700 ||
		brokervault.CheckFilesystemACL(guardPath, false) != nil {
		return errors.New("the independent broker spend checkpoint directory has unsafe ownership or access")
	}
	if err := checkPrivateBrokerEntries(guardPath, uid, brokerpolicy.ClosedLaunchDirectory); err != nil {
		return err
	}
	info, err = os.Lstat(filepath.Join(base, "state"))
	if err != nil || !info.IsDir() || !owned(info, uint64(uid)) || info.Mode().Perm() != 0700 {
		return errors.New("the broker state directory has unsafe ownership or permissions")
	}
	// Go may log HTTP/2 headers when diagnostic tracing is enabled.
	for _, name := range []string{"GODEBUG", "SSLKEYLOGFILE", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if os.Getenv(name) != "" {
			return errors.New("remove transport debug or trust overrides from the broker environment")
		}
	}
	return nil
}

// Readiness is a credential observation. Mutable spend-state scans are kept
// out of this child so a concurrent ledger rename cannot mimic a locked key.
func installedReadinessAccount() error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("the credential broker requires macOS arm64")
	}
	uid := os.Geteuid()
	u, err := user.Lookup(account)
	if err != nil || uid == 0 || uid != os.Getuid() || strconv.Itoa(uid) != u.Uid {
		return errors.New("use the dedicated nwfactorybroker login account")
	}
	binary := filepath.Join(base, "factory-credential-broker")
	exe, err := os.Executable()
	if err != nil || exe != binary || protectedInstallDirectory(base) != nil {
		return errors.New("use the administrator-installed credential broker")
	}
	info, err := os.Lstat(binary)
	if err != nil || !secureRegular(info, 0) || info.Mode().Perm()&0022 != 0 ||
		brokervault.CheckFilesystemACL(binary, false) != nil {
		return errors.New("the installed credential broker has unsafe permissions")
	}
	return nil
}

func owned(info os.FileInfo, uid uint64) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && uint64(stat.Uid) == uid
}
