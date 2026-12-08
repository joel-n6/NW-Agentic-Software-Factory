package main

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStatusReplyBoundsWorkerOutput(t *testing.T) {
	var reply statusReply
	output := bytes.Repeat([]byte{1}, 1<<20)
	if written, err := reply.Write(output); err != nil || written != len(output) ||
		reply.Len() != 2 || len(reply.Bytes()) != 2 {
		t.Fatalf("worker status capture was not bounded: written=%d retained=%d err=%v",
			written, reply.Len(), err)
	}
}

func TestReadinessChildIsBoundedAndReturnsNoKey(t *testing.T) {
	start := time.Now()
	if key, err := runReadinessChild(t.Context(), "/bin/sh", []string{"-c", "while :; do :; done"}, 30*time.Millisecond); err == nil || len(key) != 0 || time.Since(start) > 3*time.Second {
		t.Fatalf("stalled child was not bounded: key bytes %d, error %v", len(key), err)
	}
	for _, row := range []struct {
		command string
		want    bool
	}{
		{"printf '\\001'", true},
		{"printf 'synthetic-secret'", false},
		{"printf '\\001\\001'", false},
	} {
		key, err := runReadinessChild(context.Background(), "/bin/sh", []string{"-c", row.command}, time.Second)
		if (err == nil) != row.want || row.want && !bytes.Equal(key, []byte{1}) || !row.want && len(key) != 0 {
			t.Fatalf("unexpected readiness child response for %q", row.command)
		}
	}
}

func TestBrokerShutdownReapsActiveReadinessHandler(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("readiness requires a non-root controller")
	}
	entered := make(chan struct{})
	exited := make(chan struct{})
	readiness := newReadinessHandler(t.Context(), func(ctx context.Context) ([]byte, error) {
		close(entered)
		<-ctx.Done()
		close(exited)
		return nil, ctx.Err()
	})
	dir := unixRuntime(t)
	cancel, done := startBrokerEndpoints(t, dir, http.NotFoundHandler(), http.NotFoundHandler(), readiness)
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		client := unixClient(filepath.Join(dir, readinessName))
		defer client.CloseIdleConnections()
		response, err := client.Get("http://broker.invalid" + credentialStatusPath)
		if err == nil {
			response.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("readiness handler did not start")
	}
	cancel()
	waitStopped(t, done)
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("broker exited before stopping the readiness child")
	}
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Fatal("readiness request did not end after shutdown")
	}
}
