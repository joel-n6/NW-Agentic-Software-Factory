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
	brokerControlPath  = "/Library/Application Support/NW Agentic Software Factory/Broker/run/control.sock"
	brokerRevokePath   = "/v1/control/revoke"
	brokerClosePath    = "/v1/control/close-undispatched"
	brokerRevokeWindow = 3 * time.Second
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
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return brokerRevocationUnconfirmed
	}
	ctx, cancel := context.WithTimeout(ctx, brokerRevokeWindow)
	defer cancel()
	broker, err := user.Lookup("nwfactorybroker")
	if err != nil {
		return brokerRevocationUnconfirmed
	}
	uid, err := strconv.ParseUint(broker.Uid, 10, 32)
	callerUID := os.Geteuid()
	if err != nil || uid == 0 || callerUID < 0 || uid == uint64(callerUID) {
		return brokerRevocationUnconfirmed
	}
	clients, err := user.LookupGroup("nwfactoryclients")
	if err != nil {
		return brokerRevocationUnconfirmed
	}
	gid, err := strconv.ParseUint(clients.Gid, 10, 32)
	if err != nil || gid == 0 || !protectedControlSocket(brokerControlPath, uint32(uid), uint32(gid)) {
		return brokerRevocationUnconfirmed
	}
	return sendControlRequest(ctx, brokerControlPath, uint32(uid), operation, ref)
}

func protectedControlSocket(path string, uid, gid uint32) bool {
	socket, err := os.Lstat(path)
	if err != nil || socket.Mode()&os.ModeType != os.ModeSocket || socket.Mode().Perm() != 0o660 ||
		!controlOwner(socket, uid, &gid) {
		return false
	}
	run := filepath.Dir(path)
	info, err := os.Lstat(run)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o710 || !controlOwner(info, uid, &gid) {
		return false
	}
	for parent := filepath.Dir(run); ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0o022 != 0 || !controlOwner(info, 0, nil) {
			return false
		}
		if parent == "/" {
			return true
		}
	}
}

func controlOwner(file os.FileInfo, uid uint32, gid *uint32) bool {
	owner, ok := file.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == uid && (gid == nil || owner.Gid == *gid)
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
	dialer := &net.Dialer{}
	transport := &http.Transport{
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
