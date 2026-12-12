package subscription

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// harness installs a synthetic vendor CLI as the only program on PATH.
func harness(t *testing.T, name, script string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// Keep the profile locks and the harness away from the operator's own
	// vendor profiles.
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex-home"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude-home"))
	return dir
}

// reserveAndStart takes the provider's reservation and starts a sign-in with it.
func reserveAndStart(ctx context.Context, id, before string) (<-chan string, error) {
	reservation, err := Reserve(id)
	if err != nil {
		return nil, err
	}
	return StartLogin(ctx, context.Background(), reservation, before)
}

func TestStatusClassifiesVendorReportsWithoutAccountDetails(t *testing.T) {
	for _, test := range []struct{ id, cli, script, want string }{
		{Claude, "claude", `echo '{"loggedIn":true,"authMethod":"claude.ai","email":"owner@example.invalid"}'`, SignedIn},
		{Claude, "claude", `echo 'CLI warning' >&2; echo '{"loggedIn":true,"authMethod":"claude.ai"}'`, SignedIn},
		{Claude, "claude", `echo '{"loggedIn":true,"authMethod":"api_key"}'`, OtherCredential},
		{Claude, "claude", `echo '{"loggedIn":false}'; exit 1`, SignedOut},
		{Claude, "claude", `echo '{"authMethod":"claude.ai"}'`, Unconfirmed},
		{Claude, "claude", `echo '{"loggedIn":null}'`, Unconfirmed},
		{Claude, "claude", `echo '{"loggedIn":true}'`, Unconfirmed},
		{Claude, "claude", `echo 'not json'`, Unconfirmed},
		{Claude, "claude", `exit 3`, Unconfirmed},
		{Claude, "other", ``, Missing},
		{Codex, "codex", `echo 'Logged in using ChatGPT' >&2`, SignedIn},
		{Codex, "codex", `echo 'Logged in using an API key - sk-fixture'`, OtherCredential},
		{Codex, "codex", `echo 'Not logged in'; exit 1`, SignedOut},
		{Codex, "codex", `if [ "$1" = -c ]; then echo 'Not logged in'; exit 1; fi; echo 'Logged in using ChatGPT'`, OtherStore},
		{Codex, "codex", `if [ "$1" = -c ]; then echo 'Not logged in'; exit 1; fi; echo 'Logged in using an API key - sk-fixture'`, OtherCredential},
		{Codex, "codex", `if [ "$1" = -c ]; then echo 'Not logged in'; exit 1; fi; echo 'unrecognized report'`, Unconfirmed},
		{Codex, "codex", `if [ "$1" = -c ]; then echo 'Not logged in'; exit 1; fi; exit 1`, Unconfirmed},
		{Codex, "codex", `echo 'Error loading configuration'; exit 1`, Unconfirmed},
		// Only exact status lines with Codex's own exit statuses count.
		{Codex, "codex", `echo 'Not logged in'; exit 0`, Unconfirmed},
		{Codex, "codex", `echo 'Logged in using ChatGPT'; exit 1`, Unconfirmed},
		{Codex, "codex", `echo 'Error: config says Not logged in'; exit 1`, Unconfirmed},
		{Codex, "codex", `echo 'Not logged in'; echo 'Not logged in'; exit 1`, Unconfirmed},
		{Codex, "codex", `echo 'warning: update available'; echo 'Not logged in'; exit 1`, SignedOut},
		{Codex, "codex", `if [ "$1" = -c ]; then echo 'Not logged in'; exit 1; fi; echo 'Error: Logged in check failed'; exit 1`, Unconfirmed},
		{"unknown", "claude", ``, Unconfirmed},
	} {
		harness(t, test.cli, test.script)
		if got := Status(context.Background(), test.id); got != test.want {
			t.Errorf("%s with %q: status %q, wanted %q", test.id, test.script, got, test.want)
		}
	}
}

func TestTimedOutStatusDiscardsPartialSuccess(t *testing.T) {
	harness(t, "codex", "echo 'Logged in using ChatGPT'; exec /bin/sleep 5")
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if got := Status(ctx, Codex); got != Unconfirmed {
		t.Fatalf("timed-out harness status = %q, want %q", got, Unconfirmed)
	}
}

func TestHarnessReceivesFixedArgumentsAndNoExportedCredentials(t *testing.T) {
	record := filepath.Join(t.TempDir(), "record")
	script := `{ echo "$@"; /usr/bin/env; } > "` + record + `"; echo 'Logged in using ChatGPT'`
	harness(t, "codex", script)
	t.Setenv("OPENAI_API_KEY", "sk-fixture-must-not-reach-the-harness")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "fixture-token-must-not-reach-the-harness")
	if got := Status(context.Background(), Codex); got != SignedIn {
		t.Fatalf("status %q", got)
	}
	seen, err := os.ReadFile(record)
	if err != nil || !strings.HasPrefix(string(seen), "-c cli_auth_credentials_store=\"keyring\" login status\n") ||
		strings.Contains(string(seen), "fixture") {
		t.Fatalf("harness saw unexpected input: %q, %v", seen, err)
	}
}

func TestOnlySelectedVendorProfileIsInherited(t *testing.T) {
	profiles := func() {
		t.Setenv("CODEX_HOME", "/test/codex-profile")
		t.Setenv("CLAUDE_CONFIG_DIR", "/test/claude-profile")
	}
	harness(t, "codex", `[ "$CODEX_HOME" = /test/codex-profile ] && [ -z "$CLAUDE_CONFIG_DIR" ] && echo 'Logged in using ChatGPT'`)
	profiles()
	if got := Status(context.Background(), Codex); got != SignedIn {
		t.Fatalf("Codex status = %q", got)
	}
	harness(t, "claude", `[ "$CLAUDE_CONFIG_DIR" = /test/claude-profile ] && [ -z "$CODEX_HOME" ] && echo '{"loggedIn":true,"authMethod":"claude.ai"}'`)
	profiles()
	if got := Status(context.Background(), Claude); got != SignedIn {
		t.Fatalf("Claude status = %q", got)
	}
}

func TestLoginReportsTheVendorOutcomeAndRefusesASecondPrompt(t *testing.T) {
	// Claude sign-in is offered only on macOS. TestClaudeSignInIsOfferedOnlyOnMacOS
	// covers its refusal elsewhere.
	if runtime.GOOS == "darwin" {
		dir := t.TempDir()
		gate := filepath.Join(dir, "gate")
		// The synthetic harness waits in login, then reports a subscription.
		harness(t, "claude", `if [ "$2" = login ]; then [ "$3" = --claudeai ] || exit 9; while [ ! -e "`+gate+`" ]; do /bin/sleep 0.01; done; exit 0; fi
echo '{"loggedIn":true,"authMethod":"claude.ai"}'`)
		result, err := reserveAndStart(t.Context(), Claude, SignedOut)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reserveAndStart(t.Context(), Claude, SignedOut); err != ErrBusy {
			t.Fatalf("second prompt: %v", err)
		}
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case state := <-result:
			if state != "ready" {
				t.Fatalf("state %q", state)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("login did not finish")
		}
	}

	// A second sign-in for the same provider is refused while one is open.
	gate := filepath.Join(t.TempDir(), "gate")
	harness(t, "codex", `case "$*" in *status) echo 'Logged in using ChatGPT' ;; *) while [ ! -e "`+gate+`" ]; do /bin/sleep 0.01; done ;; esac`)
	result, err := reserveAndStart(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reserveAndStart(t.Context(), Codex, SignedOut); err != ErrBusy {
		t.Fatalf("second prompt: %v", err)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != "ready" {
		t.Fatalf("state %q", state)
	}

	harness(t, "codex", `case "$*" in *status) echo 'Not logged in'; exit 1 ;; *) exit 1 ;; esac`)
	result, err = reserveAndStart(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != "failed" {
		t.Fatalf("declined login reported %q", state)
	}
	// A harness that fails and cannot report its state is distinguished from
	// a sign-in the operator declined.
	harness(t, "codex", `echo 'Error loading configuration'; exit 1`)
	if result, err = reserveAndStart(t.Context(), Codex, SignedOut); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != HarnessError {
		t.Fatalf("broken harness reported %q", state)
	}
	// A launcher that exits cleanly while the harness still reads signed out
	// stays open until the timeout, because a child may still be signing in.
	harness(t, "codex", `case "$*" in *status) echo 'Not logged in'; exit 1 ;; esac`)
	short, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer stop()
	if result, err = reserveAndStart(short, Codex, SignedOut); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != "expired" {
		t.Fatalf("unconfirmed login reported %q", state)
	}
	// An earlier credential the harness still reports is not this attempt's
	// outcome, so a new sign-in keeps waiting.
	harness(t, "codex", `echo 'Logged in using an API key'`)
	short2, stop2 := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer stop2()
	if result, err = reserveAndStart(short2, Codex, SignedOut); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != "expired" {
		t.Fatalf("new sign-in with an earlier credential reported %q", state)
	}
	// A replacement whose launcher finishes ends unconfirmed, whatever the
	// harness reports.
	harness(t, "codex", `echo 'Logged in using ChatGPT'`)
	if result, err = reserveAndStart(t.Context(), Codex, OtherCredential); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != Unconfirmed {
		t.Fatalf("replacement reported %q", state)
	}
	if _, err := reserveAndStart(t.Context(), "unknown", SignedOut); err != ErrUnknown {
		t.Fatalf("unknown provider: %v", err)
	}
	harness(t, "other", ``)
	if _, err := reserveAndStart(t.Context(), Claude, SignedOut); err != ErrUnavailable {
		t.Fatalf("missing harness: %v", err)
	}
}

func TestAntigravityIsOpenedButNeverReportedAsSignedIn(t *testing.T) {
	previousApp, previousOpen := antigravityApp, openCommand
	t.Cleanup(func() { antigravityApp, openCommand = previousApp, previousOpen })
	antigravityApp = filepath.Join(t.TempDir(), "absent.app")
	if got := Status(context.Background(), Gemini); got != Missing {
		t.Fatalf("absent application: %q", got)
	}
	if _, err := reserveAndStart(t.Context(), Gemini, SignedOut); err != ErrUnavailable {
		t.Fatalf("absent application: %v", err)
	}
	if runtime.GOOS == "darwin" {
		antigravityApp = t.TempDir()
		record := filepath.Join(t.TempDir(), "record")
		openCommand = filepath.Join(harness(t, "open", `echo "$@" > "`+record+`"`), "open")
		result, err := reserveAndStart(t.Context(), Gemini, SignedOut)
		if err != nil {
			t.Fatal(err)
		}
		if state := <-result; state != "opened" {
			t.Fatalf("state %q", state)
		}
		if seen, _ := os.ReadFile(record); string(seen) != antigravityApp+"\n" {
			t.Fatalf("open received %q", seen)
		}
		for _, account := range Accounts(context.Background()) {
			if account.ID == Gemini && (account.Verifiable || account.Status != AppManaged) {
				t.Fatalf("unexpected account: %+v", account)
			}
		}
	}
}

func TestLinuxStatusReachesTheSessionKeyringWithoutDesktopOrCredentialVariables(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		names := environmentNames("linux", "codex", interactive)
		if !slices.Contains(names, "DBUS_SESSION_BUS_ADDRESS") || !slices.Contains(names, "XDG_RUNTIME_DIR") ||
			slices.Contains(names, "DISPLAY") != interactive || slices.Contains(names, "XAUTHORITY") != interactive ||
			slices.Contains(names, "OPENAI_API_KEY") || slices.Contains(names, "CODEX_API_KEY") {
			t.Fatalf("incorrect Linux environment for interactive=%v: %v", interactive, names)
		}
	}
	if names := environmentNames("darwin", "claude", true); slices.Contains(names, "DBUS_SESSION_BUS_ADDRESS") || slices.Contains(names, "DISPLAY") {
		t.Fatalf("macOS harness received Linux session variables: %v", names)
	}
	t.Setenv("OPENAI_API_KEY", "fixture-secret")
	if env := strings.Join(environment("codex", true), "\n"); strings.Contains(env, "fixture-secret") {
		t.Fatal("exported credential reached the harness environment")
	}
}

func TestStoreLabelsNameTheKeychainOnlyOnMacOS(t *testing.T) {
	for _, account := range accountsFor("linux") {
		if strings.Contains(account.Store, "macOS") {
			t.Fatalf("Linux store label names macOS: %+v", account)
		}
	}
	if store := accountsFor("darwin")[1].Store; !strings.Contains(store, "macOS Keychain") {
		t.Fatalf("macOS Codex store label: %q", store)
	}
}

func TestClaudeSignInIsOfferedOnlyOnMacOS(t *testing.T) {
	for _, account := range accountsFor("linux") {
		if account.ID == Claude && account.SignIn || account.ID == Codex && !account.SignIn {
			t.Fatalf("Linux sign-in availability: %+v", account)
		}
	}
	for _, account := range accountsFor("darwin") {
		if !account.SignIn {
			t.Fatalf("macOS sign-in unavailable: %+v", account)
		}
	}
	if runtime.GOOS != "darwin" {
		record := filepath.Join(t.TempDir(), "record")
		harness(t, "claude", `echo "$@" > "`+record+`"`)
		if _, err := reserveAndStart(t.Context(), Claude, SignedOut); err != ErrUnavailable {
			t.Fatalf("Claude sign-in outside macOS: %v", err)
		}
		if _, err := os.Stat(record); !os.IsNotExist(err) {
			t.Fatal("Claude Code was started outside macOS")
		}
	}
}

func TestProviderStaysUnavailableAfterAnUnconfirmedStop(t *testing.T) {
	harness(t, "codex", `echo 'Logged in using ChatGPT'`)
	stuck.Store(Codex, true)
	t.Cleanup(func() { stuck.Delete(Codex) })
	if got := Status(t.Context(), Codex); got != StopUnconfirmed {
		t.Fatalf("status %q", got)
	}
	if _, err := reserveAndStart(t.Context(), Codex, SignedOut); err != ErrStopUnconfirmed {
		t.Fatalf("sign-in after an unconfirmed stop: %v", err)
	}
	if got := Status(t.Context(), Claude); got == StopUnconfirmed {
		t.Fatal("another provider was blocked")
	}
}

func TestRelativeProfileDirectoriesAreResolvedForTheHarness(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("CODEX_HOME", "profiles/codex")
	t.Setenv("CLAUDE_CONFIG_DIR", "/absolute/claude")
	want := filepath.Join(dir, "profiles", "codex")
	if !slices.Contains(environment("codex", false), "CODEX_HOME="+want) {
		t.Fatalf("relative CODEX_HOME not resolved: %v", environment("codex", false))
	}
	if !slices.Contains(environment("claude", false), "CLAUDE_CONFIG_DIR=/absolute/claude") {
		t.Fatal("absolute CLAUDE_CONFIG_DIR changed")
	}
}

// With none of the allowed variables set, the harness still receives an empty
// environment rather than inheriting the console's.
func TestHarnessEnvironmentIsNeverInherited(t *testing.T) {
	for _, name := range environmentNames("linux", "codex", true) {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	for _, name := range environmentNames("linux", "claude", true) {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	for _, harness := range []string{"claude", "codex", openCommand} {
		for _, interactive := range []bool{false, true} {
			if env := environment(harness, interactive); env == nil || len(env) != 0 {
				t.Fatalf("%s environment %q", harness, env)
			}
		}
	}
}

// Status output past the cap is not a complete report, so it reads as
// unconfirmed even when its beginning looks like one.
func TestTruncatedStatusIsUnconfirmed(t *testing.T) {
	harness(t, "codex", `echo 'Not logged in'; /usr/bin/head -c 70000 /dev/zero | /usr/bin/tr '\0' x; echo; exit 1`)
	if got := Status(context.Background(), Codex); got != Unconfirmed {
		t.Fatalf("Codex status = %q", got)
	}
	harness(t, "claude", `echo '{"loggedIn":false}'; /usr/bin/head -c 70000 /dev/zero | /usr/bin/tr '\0' ' '; exit 1`)
	if got := Status(context.Background(), Claude); got != Unconfirmed {
		t.Fatalf("Claude status = %q", got)
	}
	// Output within the cap is still classified.
	harness(t, "codex", `echo 'Not logged in'; exit 1`)
	if got := Status(context.Background(), Codex); got != SignedOut {
		t.Fatalf("Codex status = %q", got)
	}
}

// A Codex profile whose readbacks both report signed out but that still holds
// auth.json, for example because Codex itself is configured for the keyring,
// is not reported signed out, so replacing it asks for confirmation.
func TestCodexAuthFileIsNotReportedSignedOut(t *testing.T) {
	harness(t, "codex", `echo 'Not logged in'; exit 1`)
	directory, _ := profileDirectory(Codex)
	if got := Status(context.Background(), Codex); got != SignedOut {
		t.Fatalf("empty profile: %q", got)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	// The file is never read, so its contents do not matter.
	if err := os.WriteFile(filepath.Join(directory, "auth.json"), nil, 0o000); err != nil {
		t.Fatal(err)
	}
	if got := Status(context.Background(), Codex); got != UnreadFile {
		t.Fatalf("profile with auth.json: %q", got)
	}
}

// A keyring sign-in also deletes a file-store credential, so a profile with
// both is reported as such and the replacement warning covers the file.
func TestCodexKeyringSignInWithAuthFileIsReportedWithTheFile(t *testing.T) {
	harness(t, "codex", `echo 'Logged in using ChatGPT'`)
	directory, _ := profileDirectory(Codex)
	if got := Status(context.Background(), Codex); got != SignedIn {
		t.Fatalf("keyring sign-in without a file: %q", got)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "auth.json"), nil, 0o000); err != nil {
		t.Fatal(err)
	}
	if got := Status(context.Background(), Codex); got != SignedInWithFile {
		t.Fatalf("keyring sign-in with auth.json: %q", got)
	}
}

// A different keyring credential with an auth.json is also reported with
// the file, so confirming the replacement covers both.
func TestCodexOtherCredentialWithAuthFileIsReportedWithTheFile(t *testing.T) {
	harness(t, "codex", `echo 'Logged in using an API key'`)
	directory, _ := profileDirectory(Codex)
	if got := Status(context.Background(), Codex); got != OtherCredential {
		t.Fatalf("keyring API key without a file: %q", got)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "auth.json"), nil, 0o000); err != nil {
		t.Fatal(err)
	}
	if got := Status(context.Background(), Codex); got != OtherWithFile {
		t.Fatalf("keyring API key with auth.json: %q", got)
	}
}

// An API key in Codex's configured store can live in auth.json, which a
// keyring sign-in deletes, so that case is reported with the file too.
func TestCodexConfiguredStoreAPIKeyWithAuthFileIsReportedWithTheFile(t *testing.T) {
	harness(t, "codex", `case "$*" in -c*status) echo 'Not logged in'; exit 1 ;; *status) echo 'Logged in using an API key' ;; esac`)
	directory, _ := profileDirectory(Codex)
	if got := Status(context.Background(), Codex); got != OtherCredential {
		t.Fatalf("configured-store API key without a file: %q", got)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "auth.json"), nil, 0o000); err != nil {
		t.Fatal(err)
	}
	if got := Status(context.Background(), Codex); got != OtherWithFile {
		t.Fatalf("configured-store API key with auth.json: %q", got)
	}
}
