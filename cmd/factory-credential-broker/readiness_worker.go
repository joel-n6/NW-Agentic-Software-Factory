package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"time"
)

const readinessWorkerWindow = 2 * time.Second

type readinessHandler struct {
	http.Handler
	cancel  context.CancelFunc
	mu      sync.Mutex
	closing bool
	active  sync.WaitGroup
}

func newBoundedReadinessHandler(parent context.Context) *readinessHandler {
	return newReadinessHandler(parent, boundedReadinessWorker)
}

func newReadinessHandler(parent context.Context, read func(context.Context) ([]byte, error)) *readinessHandler {
	ctx, cancel := context.WithCancel(parent)
	h := &readinessHandler{cancel: cancel}
	h.Handler = withCredentialStatus(http.NotFoundHandler(), func() ([]byte, error) { return read(ctx) })
	return h
}

func (h *readinessHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	h.active.Add(1)
	h.mu.Unlock()
	defer h.active.Done()
	h.Handler.ServeHTTP(w, r)
}

func (h *readinessHandler) Close() {
	h.mu.Lock()
	h.closing = true
	h.cancel()
	h.mu.Unlock()
	h.active.Wait()
}

// Keep a stalled Security.framework read out of the long-lived broker. The
// child returns one status byte, never the credential or its digest.
func boundedReadinessWorker(ctx context.Context) ([]byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, errors.New("Keychain readiness cannot be confirmed")
	}
	return runReadinessChild(ctx, executable, []string{"readiness-worker"}, readinessWorkerWindow)
}

func runReadinessChild(parent context.Context, executable string, args []string, window time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, window)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Stdin = nil
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	var response bytes.Buffer
	cmd.Stdout = &response
	if err := cmd.Run(); err != nil || ctx.Err() != nil || !bytes.Equal(response.Bytes(), []byte{1}) {
		return nil, errors.New("Keychain readiness cannot be confirmed")
	}
	return []byte{1}, nil
}
