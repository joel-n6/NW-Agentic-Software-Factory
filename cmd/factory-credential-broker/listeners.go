package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

type brokerEndpoint struct {
	path     string
	handler  http.Handler
	previous os.FileInfo
}

// One process lock protects startup, recovery, and shutdown of all sockets.
// The SSH relay forwards only the data socket.
func serve(ctx context.Context, dir string, controllerUID uint32, gateway, control, readiness http.Handler) error {
	lock, err := os.OpenFile(filepath.Join(dir, "serve.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return errors.New("cannot open the broker listener lock")
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() || !owned(info, uint64(os.Geteuid())) || info.Mode().Perm() != 0600 ||
		unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return errors.New("another broker is serving or the listener lock is unsafe")
	}

	endpoints := []brokerEndpoint{
		{path: filepath.Join(dir, socketName), handler: gateway},
		{path: filepath.Join(dir, controlName), handler: control},
		{path: filepath.Join(dir, readinessName), handler: readiness},
	}
	for i := range endpoints {
		p := &endpoints[i]
		p.previous, err = inspectSocket(p.path)
		if err != nil {
			return err
		}
	}
	var listeners []*net.UnixListener
	for _, p := range endpoints {
		listener, err := bindSocket(p.path, p.previous)
		if err != nil {
			return err
		}
		defer listener.Close()
		listeners = append(listeners, listener)
	}

	var servers []*http.Server
	results := make(chan error, len(endpoints))
	for i, p := range endpoints {
		// Guest activity on the data socket cannot use the control socket's
		// accept budget, connection slots, or request-rate allowances.
		quotas := newPeerQuotas()
		server := &http.Server{Handler: quotas.limitRequests(p.handler), ConnContext: brokerConnContext,
			ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 12 * time.Second,
			WriteTimeout: contracts.MaxLaunchWindow + 10*time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
		server.SetKeepAlivesEnabled(false)
		servers = append(servers, server)
		go func(listener *net.UnixListener) {
			bounded := newQuotaListener(listener, quotas)
			bounded.controllerUID = &controllerUID
			results <- server.Serve(bounded)
		}(listeners[i])
	}
	left := len(servers)
	select {
	case err = <-results:
		left--
	case <-ctx.Done():
	}
	for _, server := range servers {
		_ = server.Close()
	}
	if managed, ok := readiness.(interface{ Close() }); ok {
		managed.Close()
	}
	for range left {
		if next := <-results; !errors.Is(next, http.ErrServerClosed) && next != nil {
			err = next
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func inspectSocket(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSocket == 0 || !owned(info, uint64(os.Geteuid())) {
		return nil, errors.New("refusing occupied broker endpoint")
	}
	conn, err := net.DialTimeout("unix", path, 200*time.Millisecond)
	if err == nil {
		_ = conn.Close()
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return nil, errors.New("refusing broker endpoint without confirmed stale socket")
	}
	return info, nil
}

func bindSocket(path string, previous os.FileInfo) (*net.UnixListener, error) {
	if previous != nil {
		now, err := os.Lstat(path)
		if err != nil || !os.SameFile(now, previous) {
			return nil, errors.New("broker endpoint changed before recovery")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// The private parent directory admits only the enrolled controller.
	if err := os.Chmod(path, 0666); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}
