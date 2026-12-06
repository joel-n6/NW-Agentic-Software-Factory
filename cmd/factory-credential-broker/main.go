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
	"net"
	"net/http"
	"net/netip"
	"os"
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
	account      = "nwfactorybroker"
	base         = "/Library/Application Support/NW Agentic Software Factory/Broker"
	socketName   = "gateway.sock"
	maxPlanBytes = 1 << 20
	usage        = "usage: factory-credential-broker enroll | init LIMIT_MICRO_USD | unit < request.json | route PEER_IPV4 | approve PLAN_SHA256 < plan.json | serve"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "unit" && len(args) == 1 {
		return printWorkerUnit(os.Stdin, os.Stdout)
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
	if err := installedAccount(); err != nil {
		return err
	}
	unix.Umask(0077)
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return errors.New("cannot disable core dumps")
	}
	state := filepath.Join(base, "state")
	switch {
	case args[0] == "init" && len(args) == 2:
		cap, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || cap <= 0 {
			return errors.New("a positive budget in integer micro-USD is required")
		}
		return brokerpolicy.Initialize(state, cap)
	case args[0] == "enroll" && len(args) == 1:
		return brokervault.Enroll()
	case args[0] == "serve" && len(args) == 1:
		policy, err := brokerpolicy.Open(ctx, state)
		if err != nil {
			return err
		}
		return serve(ctx, filepath.Join(base, "run"), brokertransport.New(policy.Authorize, brokervault.Read))
	case args[0] == "approve" && len(args) == 2:
		grants, err := readPlan(os.Stdin, args[1])
		if err != nil {
			return err
		}
		policy, err := brokerpolicy.Open(ctx, state)
		if err != nil {
			return err
		}
		key, err := brokervault.Read()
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
	for path := base; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 || !owned(info, 0) {
			return errors.New("the broker installation needs a root-owned protected directory")
		}
		if path == "/" {
			break
		}
	}
	info, err := os.Lstat(binary)
	if err != nil || !info.Mode().IsRegular() || !owned(info, 0) || info.Mode().Perm()&0022 != 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		return errors.New("the broker executable must be a protected regular file")
	}
	for name, mode := range map[string]os.FileMode{"state": 0700, "run": 0711} {
		info, err := os.Lstat(filepath.Join(base, name))
		if err != nil || !info.IsDir() || !owned(info, uid) || info.Mode().Perm() != mode {
			return errors.New("the broker state or socket directory has unsafe ownership or permissions")
		}
	}
	// Go may log HTTP/2 headers when diagnostic tracing is enabled.
	for _, name := range []string{"GODEBUG", "SSLKEYLOGFILE", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if os.Getenv(name) != "" {
			return errors.New("remove transport debug or trust overrides from the broker environment")
		}
	}
	return nil
}

func owned(info os.FileInfo, uid int) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && uint64(stat.Uid) == uint64(uid)
}

// A process-lifetime lock makes socket recovery safe after interruption.
func serve(ctx context.Context, dir string, handler http.Handler) error {
	lock, err := os.OpenFile(filepath.Join(dir, "serve.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return errors.New("cannot open the broker listener lock")
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() || !owned(info, os.Geteuid()) || info.Mode().Perm() != 0600 ||
		unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return errors.New("another broker is serving or the listener lock is unsafe")
	}
	path := filepath.Join(dir, socketName)
	if previous, err := os.Lstat(path); err == nil {
		if previous.Mode()&os.ModeSocket == 0 || !owned(previous, os.Geteuid()) {
			return errors.New("refusing occupied broker endpoint")
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	// The runtime user can connect; each request still needs an approved, single-use bearer.
	if err := os.Chmod(path, 0666); err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 12 * time.Second,
		WriteTimeout: contracts.MaxLaunchWindow + 10*time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	server.SetKeepAlivesEnabled(false)
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = server.Close()
		case <-done:
		}
	}()
	err = server.Serve(listener)
	close(done)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
