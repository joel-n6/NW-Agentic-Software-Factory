package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBootServiceCannotFallBackToLoginVault(t *testing.T) {
	path := filepath.Join(t.TempDir(), launchAgentName)
	if err := requireSystemModeForBootService(path, false); err != nil {
		t.Fatalf("legacy login installation was rejected: %v", err)
	}
	if err := os.WriteFile(path, []byte("synthetic service"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := requireSystemModeForBootService(path, false); err == nil {
		t.Fatal("System service admitted a missing vault marker")
	}
	if err := requireSystemModeForBootService(path, true); err != nil {
		t.Fatalf("System service rejected its selected vault: %v", err)
	}
	if err := requireSystemModeForBootService("/dev/null/child", true); err != nil {
		t.Fatalf("validated System mode depended on LaunchDaemons access: %v", err)
	}
}
