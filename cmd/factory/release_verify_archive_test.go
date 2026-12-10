package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestCandidateBuildReadbackDoesNotCallAnUnavailableObservationAChange(t *testing.T) {
	first := github.ReleaseBuild{State: "artifact_observed", Revision: "reviewed", RunID: 7, Attempt: 1}
	tests := []struct {
		name     string
		readback github.ReleaseBuild
		code     string
	}{
		{"matching", first, ""},
		{"rate limited", github.ReleaseBuild{State: "hold", Reason: "access_or_rate_limit"}, contracts.CodeUnknown},
		{"changed artifact", github.ReleaseBuild{State: "artifact_observed", Revision: "reviewed", RunID: 7, Attempt: 1, ArtifactID: 8}, contracts.CodeConflict},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			first.ObservedAt = time.Now()
			err := confirmCandidateBuildReadback(first, test.readback)
			if test.code == "" && err == nil {
				return
			}
			var typed *contracts.Error
			if !errors.As(err, &typed) || typed.Code != test.code {
				t.Fatalf("readback returned %v, want %s", err, test.code)
			}
		})
	}
}

func TestInitialCandidateObservationPreservesUncertainty(t *testing.T) {
	err := unconfirmedCandidateBuild(github.ReleaseBuild{State: "hold", Reason: "access_or_rate_limit"}, "candidate build not confirmed: ")
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown {
		t.Fatalf("initial observation returned %v, want unknown", err)
	}
}

func TestCandidateObservationPreservesCancellation(t *testing.T) {
	for _, tc := range []struct {
		cause error
		code  string
	}{{context.Canceled, contracts.CodeCanceled}, {context.DeadlineExceeded, contracts.CodeExpired}} {
		err := candidateReadbackInterrupted(tc.cause)
		var typed *contracts.Error
		if !errors.As(err, &typed) || typed.Code != tc.code || !errors.Is(err, tc.cause) {
			t.Fatalf("observation returned %v, want %s", err, tc.code)
		}
	}
}

func TestVerifiedArchiveReceiptPublicationChecksCancellation(t *testing.T) {
	for _, interruptedBeforeWrite := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		writer := &cancelOnReceiptWrite{cancel: cancel}
		if interruptedBeforeWrite {
			cancel()
		}
		encoder := json.NewEncoder(writer)
		err := writeVerifiedCandidateArchive(ctx, encoder, github.VerifiedCandidateArchive{SchemaVersion: contracts.Version})
		var typed *contracts.Error
		if !errors.As(err, &typed) || typed.Code != contracts.CodeCanceled || writer.wrote == interruptedBeforeWrite {
			t.Fatalf("archive receipt publication ignored cancellation: %v", err)
		}
		cancel()
	}
	var output bytes.Buffer
	if err := writeVerifiedCandidateArchive(t.Context(), json.NewEncoder(&output), github.VerifiedCandidateArchive{SchemaVersion: contracts.Version}); err != nil || output.Len() == 0 {
		t.Fatalf("archive receipt was not published: %v", err)
	}
}

type blockedReceiptWriter struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockedReceiptWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return len(p), nil
}

func TestVerifiedArchiveReceiptPublicationStopsOnBlockedStdout(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	writer := &blockedReceiptWriter{entered: make(chan struct{}), release: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		result <- writeVerifiedCandidateArchive(ctx, json.NewEncoder(writer), github.VerifiedCandidateArchive{SchemaVersion: contracts.Version})
	}()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("receipt write never reached blocked stdout")
	}
	cancel()
	select {
	case err := <-result:
		var typed *contracts.Error
		if !errors.As(err, &typed) || typed.Code != contracts.CodeCanceled {
			t.Fatalf("blocked stdout returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked stdout prevented cancellation")
	}
	close(writer.release)
}

func TestVerifyArchiveRunStopsOnBlockedCombinedOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	combined := &blockedReceiptWriter{entered: make(chan struct{}), release: make(chan struct{})}
	result := make(chan int, 1)
	go func() { result <- run(ctx, []string{"release", "verify-archive"}, combined, combined) }()
	select {
	case <-combined.entered:
	case <-time.After(time.Second):
		t.Fatal("diagnostic did not reach blocked combined output")
	}
	cancel()
	select {
	case code := <-result:
		if code != 1 {
			t.Fatalf("canceled command exited with %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked combined output prevented cancellation")
	}
	close(combined.release)
}

func TestVerifyArchiveInvalidFlagsRespectBlockedDiagnostic(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	combined := &blockedReceiptWriter{entered: make(chan struct{}), release: make(chan struct{})}
	result := make(chan int, 1)
	go func() { result <- run(ctx, []string{"release", "verify-archive", "--bad-flag"}, combined, combined) }()
	select {
	case <-combined.entered:
	case <-time.After(time.Second):
		t.Fatal("flag diagnostic did not reach blocked output")
	}
	cancel()
	select {
	case code := <-result:
		if code != 1 {
			t.Fatalf("canceled command exited with %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked flag diagnostic prevented cancellation")
	}
	close(combined.release)
}

func TestVerifyArchiveInvalidFlagsNeverWriteReceiptStream(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"release", "verify-archive", "--bad-flag"}, &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !bytes.Contains(stderr.Bytes(), []byte(`"code":"invalid"`)) {
		t.Fatalf("invalid flags wrote receipt stream or lost typed error: code=%d, stdout=%q, stderr=%q", code, stdout.String(), stderr.String())
	}
}

type shortHelpWriter struct{}

func (shortHelpWriter) Write([]byte) (int, error) { return 0, nil }

func TestVerifyArchiveHelpPreservesWriteError(t *testing.T) {
	_, err := releaseVerifyArchive(t.Context(), []string{"--help"}, shortHelpWriter{})
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("help short write returned %v", err)
	}
}

func TestVerifyArchiveReportsErrorAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var diagnostic bytes.Buffer
	if code := run(ctx, []string{"release", "verify-archive"}, &bytes.Buffer{}, &diagnostic); code != 1 || !bytes.Contains(diagnostic.Bytes(), []byte(`"code":"invalid"`)) {
		t.Fatalf("canceled command lost diagnostic: code=%d, output=%s", code, diagnostic.String())
	}
}
