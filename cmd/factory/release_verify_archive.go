package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func releaseVerifyArchive(ctx context.Context, args []string, help io.Writer) (github.VerifiedCandidateArchive, error) {
	var empty github.VerifiedCandidateArchive
	flags := flag.NewFlagSet("release verify-archive", flag.ContinueOnError)
	var flagOutput bytes.Buffer
	flags.SetOutput(&flagOutput)
	name := flags.String("repo", "", "Public GitHub repository in owner/name form")
	repositoryID := flags.Uint64("repo-id", 0, "Independently reviewed numeric repository ID")
	revision := flags.String("source-revision", "", "Independently reviewed protected main commit")
	reviewed := flags.String("reviewed-at", "", "Recorded source review time before dispatch (RFC3339)")
	run := flags.Uint64("run-id", 0, "Exact Actions workflow run ID")
	attempt := flags.Uint64("attempt", 0, "Exact Actions attempt number")
	directory := flags.String("download-dir", "", "Absolute directory containing the downloaded archive, checksum, and SPDX inventory")
	ghBinary := flags.String("gh-binary", "", "Independently reviewed absolute path to the GitHub CLI executable")
	ghSHA256 := flags.String("gh-sha256", "", "Independently reviewed SHA-256 of the GitHub CLI executable")
	if err := flags.Parse(args); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			return empty, contracts.Reject(contracts.CodeInvalid, "invalid verify-archive flags")
		}
		if writeErr := writeBytesWithContext(ctx, help, flagOutput.Bytes()); writeErr != nil {
			if cause := ctx.Err(); cause != nil {
				return empty, candidateReadbackInterrupted(cause)
			}
			return empty, writeErr
		}
		return empty, err
	}
	owner, repository, _ := strings.Cut(*name, "/")
	reviewedAt, err := time.Parse(time.RFC3339, *reviewed)
	pin := contracts.PublicGitHubRepository{Owner: owner, Name: repository, ID: *repositoryID}
	if flags.NArg() != 0 || err != nil || pin.Validate() != nil || !filepath.IsAbs(*directory) || filepath.Clean(*directory) != *directory ||
		!filepath.IsAbs(*ghBinary) || filepath.Clean(*ghBinary) != *ghBinary || !contracts.IsDigest(*ghSHA256) {
		return empty, contracts.Reject(contracts.CodeInvalid, "supply the reviewed repository, source, workflow attempt, download directory, and GitHub CLI pin")
	}
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	if token == "" {
		return empty, contracts.Reject(contracts.CodeInvalid, "supply GH_TOKEN or GITHUB_TOKEN for isolated GitHub CLI verification")
	}
	target := github.ReleaseBuildTarget{
		Repository: pin, Branch: "main", Revision: *revision, SelectedAt: reviewedAt, RunID: *run, Attempt: *attempt,
	}
	build, err := github.ObserveReleaseBuild(ctx, target)
	if cause := ctx.Err(); cause != nil {
		return empty, candidateReadbackInterrupted(cause)
	}
	if err != nil {
		return empty, err
	}
	if build.State != "artifact_observed" {
		return empty, unconfirmedCandidateBuild(build, "candidate build not confirmed: ")
	}
	verified, err := github.VerifyCandidateArchive(ctx, build, *directory, *ghBinary, *ghSHA256, token)
	if err != nil {
		return empty, err
	}
	current, err := github.ObserveReleaseBuild(ctx, target)
	if cause := ctx.Err(); cause != nil {
		return empty, candidateReadbackInterrupted(cause)
	}
	if err != nil {
		return empty, err
	}
	if err := confirmCandidateBuildReadback(build, current); err != nil {
		return empty, err
	}
	return verified, nil
}

func candidateReadbackInterrupted(cause error) error {
	code := contracts.CodeCanceled
	if cause == context.DeadlineExceeded {
		code = contracts.CodeExpired
	}
	return contracts.WithCause(code, "candidate build observation interrupted", cause)
}

func confirmCandidateBuildReadback(build, current github.ReleaseBuild) error {
	if current.State != "artifact_observed" {
		return unconfirmedCandidateBuild(current, "candidate build readback unconfirmed: ")
	}
	current.ObservedAt = build.ObservedAt
	if current != build {
		return contracts.Reject(contracts.CodeConflict, "candidate build changed during attestation verification")
	}
	return nil
}

func unconfirmedCandidateBuild(build github.ReleaseBuild, message string) error {
	return contracts.Reject(contracts.CodeUnknown, message+build.Reason)
}

func writeVerifiedCandidateArchive(ctx context.Context, encoder *json.Encoder, receipt github.VerifiedCandidateArchive) error {
	if err := ctx.Err(); err != nil {
		return candidateReadbackInterrupted(err)
	}
	writeErr := encodeWithContext(ctx, encoder, receipt)
	if err := ctx.Err(); err != nil {
		return candidateReadbackInterrupted(err)
	}
	return writeErr
}

func encodeWithContext(ctx context.Context, encoder *json.Encoder, value any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// A caller can pipe stdout to a reader that stops draining it. The CLI
	// exits after run returns, so a blocked write must not hold cancellation.
	writeDone := make(chan error, 1)
	go func() { writeDone <- encoder.Encode(value) }()
	select {
	case writeErr := <-writeDone:
		return writeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func writeBytesWithContext(ctx context.Context, writer io.Writer, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		n, err := writer.Write(value)
		if err == nil && n != len(value) {
			err = io.ErrShortWrite
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
