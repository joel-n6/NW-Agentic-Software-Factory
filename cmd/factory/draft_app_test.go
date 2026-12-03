package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDraftAppCheckRequiresExplicitCredentialInput(t *testing.T) {
	const privateValue = "synthetic-private-argument"
	base := []string{"draft-app-check", "--enrollment", "enrollment", "--target", "target", "--installation", "installation", "--effect", "draft"}
	for _, extra := range [][]string{nil, {"--app-jwt-stdin=false"}, {"--app-jwt-stdin", privateValue}, {"--" + privateValue}} {
		var out, diagnostic bytes.Buffer
		code := run(t.Context(), append(append([]string{}, base...), extra...), &out, &diagnostic)
		if code == 0 || out.Len() != 0 || !strings.Contains(diagnostic.String(), "supply --enrollment") || strings.Contains(diagnostic.String(), privateValue) {
			t.Fatalf("invalid invocation returned code %d, stdout %q, diagnostic %q", code, &out, &diagnostic)
		}
	}
}

func TestSignerInputReturnsWhenIdlePipeIsCancelled(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	if _, err := writer.WriteString("partial"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(signerInput{ctx, reader})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected signer timeout, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("signer pipe held the command past its deadline")
	}
}
