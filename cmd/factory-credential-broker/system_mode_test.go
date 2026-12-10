package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBootServiceCannotFallBackToLoginVault(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the supported broker uses macOS plutil")
	}
	path := filepath.Join(t.TempDir(), launchAgentName)
	if err := requireSystemModeForBootService(path, false); err == nil {
		t.Fatal("missing protected service manifest was admitted")
	}
	login := `<plist><dict><key>ProgramArguments</key><array><string>broker</string><string>serve</string></array></dict></plist>`
	if err := os.WriteFile(path, []byte(login), 0600); err != nil {
		t.Fatal(err)
	}
	if err := requireSystemModeForBootService(path, false); err != nil {
		t.Fatalf("login service was rejected without reading LaunchDaemons: %v", err)
	}
	if err := requireSystemModeForBootService(path, true); err == nil {
		t.Fatal("login service admitted a System vault marker")
	}
	system := strings.Replace(login, "<string>serve</string>", "<string>serv&#101;-system</string>", 1)
	if err := os.WriteFile(path, []byte(system), 0600); err != nil {
		t.Fatal(err)
	}
	if err := requireSystemModeForBootService(path, true); err != nil {
		t.Fatalf("System service rejected its protected manifest: %v", err)
	}
	if err := requireSystemModeForBootService(path, false); err == nil {
		t.Fatal("System service admitted a missing vault marker")
	}
	utf16 := make([]byte, 2, 2+len(login)*2)
	utf16[0], utf16[1] = 0xff, 0xfe
	for _, character := range strings.Replace(login, "serve</string>", "serve-system</string>", 1) {
		utf16 = append(utf16, byte(character), 0)
	}
	if err := os.WriteFile(path, utf16, 0600); err != nil {
		t.Fatal(err)
	}
	if err := requireSystemModeForBootService(path, true); err != nil {
		t.Fatalf("previously accepted UTF-16 service could not restart: %v", err)
	}
	if err := os.WriteFile(path, []byte(login+strings.Repeat(" ", 4096)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := requireSystemModeForBootService(path, false); err == nil {
		t.Fatal("oversized service manifest was admitted")
	}
}
