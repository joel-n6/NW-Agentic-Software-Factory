// Package broker authenticates the native broker's local control endpoint.
package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

const (
	brokerRunPath        = "/Library/Application Support/NW Agentic Software Factory/Broker/run"
	brokerRevokePath     = "/v1/control/revoke"
	brokerClosePath      = "/v1/control/close-undispatched"
	credentialStatusPath = "/v1/control/credential-status"
	brokerRevokeWindow   = 3 * time.Second
)

var brokerRevocationUnconfirmed = errors.New("provider grant revocation is unconfirmed")

// Revoke is the controller's independent cancellation fence.
// It sends the scoped launch identity and admits a reply only from the
// dedicated broker account on the protected local control socket.
func Revoke(ctx context.Context, ref contracts.LaunchRef) error {
	return requestControl(ctx, brokerRevokePath, ref)
}

// CloseUndispatched permanently closes the launch for the controller UID.
// The broker acknowledges after fencing existing and future approvals for
// that identity. The caller must first obtain durable local no-dispatch proof.
func CloseUndispatched(ctx context.Context, ref contracts.LaunchRef) error {
	return requestControl(ctx, brokerClosePath, ref)
}

func requestControl(ctx context.Context, operation string, ref contracts.LaunchRef) error {
	path, uid := controlEndpoint()
	if path == "" {
		return brokerRevocationUnconfirmed
	}
	ctx, cancel := context.WithTimeout(ctx, brokerRevokeWindow)
	defer cancel()
	return sendControlRequest(ctx, path, uid, operation, ref)
}

func controlEndpoint() (string, uint32) {
	return brokerEndpoint("control.sock")
}

func brokerEndpoint(name string) (string, uint32) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return "", 0
	}
	broker, err := user.Lookup("nwfactorybroker")
	if err != nil {
		return "", 0
	}
	uid, err := strconv.ParseUint(broker.Uid, 10, 32)
	callerUID := os.Geteuid()
	if err != nil || uid == 0 || callerUID < 0 || uid == uint64(callerUID) {
		return "", 0
	}
	path := filepath.Join(brokerRunPath, strconv.Itoa(callerUID), name)
	if callerUID == 0 || !protectedControlSocket(path, uint32(uid)) {
		return "", 0
	}
	return path, uint32(uid)
}

func protectedControlSocket(path string, uid uint32) bool {
	socket, err := os.Lstat(path)
	if err != nil || socket.Mode()&os.ModeType != os.ModeSocket || socket.Mode().Perm() != 0o666 ||
		!controlOwner(socket, uid) {
		return false
	}
	run := filepath.Dir(path)
	info, err := os.Lstat(run)
	if err != nil || info.Mode() != os.ModeDir|0700 || !controlOwner(info, uid) {
		return false
	}
	for parent := filepath.Dir(run); ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0o022 != 0 || !controlOwner(info, 0) {
			return false
		}
		if parent == "/" {
			return true
		}
	}
}

func controlOwner(file os.FileInfo, uid uint32) bool {
	owner, ok := file.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == uid
}

func sendControlRequest(ctx context.Context, path string, expectedUID uint32, operation string, ref contracts.LaunchRef) error {
	if err := ref.Validate(); err != nil {
		return err
	}
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(ref); err != nil {
		return brokerRevocationUnconfirmed
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://broker.invalid"+operation, &body)
	if err != nil {
		return brokerRevocationUnconfirmed
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	transport := controlTransport(path, expectedUID)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return brokerRevocationUnconfirmed
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.ContentLength != 0 {
		return brokerRevocationUnconfirmed
	}
	return nil
}

// CredentialStatus returns a local observation from a kernel-authenticated
// broker. It is neither provider reachability nor a funding decision.
func CredentialStatus(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, brokerRevokeWindow)
	defer cancel()
	if path, uid := readinessEndpoint(); path != "" {
		return credentialStatus(ctx, path, uid)
	}
	path, uid := controlEndpoint()
	return legacyStatus(ctx, path, uid)
}

// Recognize only an authenticated response on the old endpoint. A legacy
// response never authorizes a connection or confirms the key to the caller.
func legacyStatus(ctx context.Context, path string, uid uint32) string {
	// A generic busy or unavailable response also comes from a current
	// controller without a readiness listener. Only a successful status
	// response identifies the older combined listener.
	if path != "" && credentialStatus(ctx, path, uid) == "keychain-readable" {
		return "broker-upgrade-required"
	}
	return "broker-unreachable"
}

func readinessEndpoint() (string, uint32) {
	return brokerEndpoint("readiness.sock")
}

func credentialStatus(ctx context.Context, path string, uid uint32) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://broker.invalid"+credentialStatusPath, nil)
	if err != nil {
		return "broker-unreachable"
	}
	resp, err := controlTransport(path, uid).RoundTrip(req)
	if err != nil {
		return "broker-unreachable"
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNoContent && resp.ContentLength == 0:
		return "keychain-readable"
	case resp.StatusCode == http.StatusServiceUnavailable && resp.ContentLength == 0:
		return "keychain-unavailable"
	case resp.StatusCode == http.StatusConflict && resp.ContentLength == 0,
		resp.StatusCode == http.StatusTooManyRequests:
		return "probe-busy"
	default:
		return "broker-unreachable"
	}
}

func controlTransport(path string, expectedUID uint32) *http.Transport {
	dialer := &net.Dialer{}
	return &http.Transport{
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 4096,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != "broker.invalid:80" {
				return nil, brokerRevocationUnconfirmed
			}
			conn, err := dialer.DialContext(ctx, "unix", path)
			if err != nil {
				return nil, brokerRevocationUnconfirmed
			}
			uid, err := operator.ReadPeerUID(conn)
			if err != nil || uid != expectedUID {
				_ = conn.Close()
				return nil, brokerRevocationUnconfirmed
			}
			return conn, nil
		},
	}
}
