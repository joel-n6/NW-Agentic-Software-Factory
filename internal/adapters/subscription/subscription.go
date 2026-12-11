// Package subscription starts a vendor's own subscription sign-in and
// observes its result. Tokens stay in the vendor harness's credential store.
// The factory never reads, relays, or persists them.
package subscription

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	Claude = "claude"
	Codex  = "codex"
	Gemini = "gemini"

	// Local observations. None of them qualifies a route for execution.
	SignedIn        = "signed-in"
	SignedOut       = "signed-out"
	OtherCredential = "other-credential"
	Unconfirmed     = "unconfirmed"
	Missing         = "not-installed"
	AppManaged      = "app-managed"
	// OtherStore is a subscription sign-in held in the harness's configured
	// credential store instead of the keyring store the console uses.
	OtherStore = "signed-in-other-store"
	// UnreadFile means both stores Codex reads report it signed out, but its
	// profile still holds a credential file the console does not read. A
	// keyring sign-in deletes that file.
	UnreadFile = "unread-credential-file"
	// SignedInWithFile is a keyring subscription sign-in while the Codex
	// profile also holds a file-store credential. A new keyring sign-in
	// replaces the first and deletes the second.
	SignedInWithFile = "signed-in-with-credential-file"
	// OtherWithFile is a different keyring credential, such as an API key,
	// while the Codex profile also holds a file-store credential.
	OtherWithFile = "other-credential-with-credential-file"

	// HarnessError is a sign-in outcome: the harness exited with an error
	// and its status command is unreadable too.
	HarnessError = "harness-error"
	// StopUnconfirmed means the console could not confirm the harness
	// stopped. The provider stays unavailable until the console restarts.
	StopUnconfirmed = "stop-unconfirmed"

	statusTimeout = 8 * time.Second
	// inspectTimeout bounds the process-listing check before a sign-in.
	inspectTimeout = 3 * time.Second
	loginTimeout   = 5 * time.Minute
	maxOutput      = 64 << 10
)

var (
	ErrUnknown = errors.New("unknown subscription provider")
	ErrBusy    = errors.New("a sign-in for this provider is already open")
	// ErrStopUnconfirmed means an earlier harness for this provider may still
	// be running. The provider stays unavailable until the console restarts.
	ErrStopUnconfirmed = errors.New("an earlier harness for this provider could not be confirmed stopped")
	ErrUnavailable     = errors.New("the vendor sign-in is unavailable")
	// ErrAbandoned means the request that authorized the sign-in ended
	// before it could launch.
	ErrAbandoned = errors.New("the sign-in request ended before launch")
	// ErrInspectionUnavailable means the console cannot list a harness
	// group's processes, so it could not confirm a sign-in had ended.
	ErrInspectionUnavailable = errors.New("process inspection is unavailable, so a sign-in could not be confirmed ended")

	antigravityApp = "/Applications/Antigravity.app"
	openCommand    = "/usr/bin/open"
	pending        sync.Map
	// stuck holds providers whose harness could not be confirmed stopped.
	stuck sync.Map
	// fences order each provider's launches after its status readbacks in
	// flight, which may yet mark it stuck.
	fences = map[string]*sync.RWMutex{Claude: {}, Codex: {}, Gemini: {}}
	// retained holds profile locks kept for the rest of the process. The
	// reference keeps the garbage collector from closing their descriptors.
	retainedMu sync.Mutex
	retained   []*os.File
)

// Account describes one supported subscription and its local sign-in state.
type Account struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Harness  string `json:"harness"`
	// Store names where the vendor keeps the resulting tokens.
	Store string `json:"store"`
	// Verifiable is false when the vendor offers no local status command.
	Verifiable bool `json:"verifiable"`
	// SignIn is false where the console must not start this sign-in.
	SignIn bool   `json:"sign_in"`
	Status string `json:"status"`
}

// The keyring setting keeps ChatGPT tokens out of Codex's plaintext auth file.
var codexStore = []string{"-c", `cli_auth_credentials_store="keyring"`}

func accounts() []Account { return accountsFor(runtime.GOOS) }

// accountsFor names each store for the platform. Outside macOS the factory
// does not know which backend Claude Code selects.
func accountsFor(goos string) []Account {
	claude, codex := "Claude Code credential store", "Codex keyring store (system keyring)"
	if goos == "darwin" {
		claude, codex = "Claude Code credential store (macOS Keychain)", "Codex keyring store (macOS Keychain)"
	}
	return []Account{
		{ID: Claude, Provider: "Claude", Harness: "Claude Code", Store: claude, Verifiable: true, SignIn: signInAllowed(goos, Claude)},
		{ID: Codex, Provider: "ChatGPT", Harness: "Codex", Store: codex, Verifiable: true, SignIn: signInAllowed(goos, Codex)},
		{ID: Gemini, Provider: "Gemini", Harness: "Antigravity", Store: "Antigravity application", SignIn: signInAllowed(goos, Gemini)},
	}
}

// Accounts reports every supported subscription with its current status.
func Accounts(ctx context.Context) []Account {
	list := accounts()
	var wait sync.WaitGroup
	for i := range list {
		wait.Add(1)
		go func() {
			defer wait.Done()
			list[i].Status = Status(ctx, list[i].ID)
		}()
	}
	wait.Wait()
	return list
}

// Status runs only the vendor's status command. Its output is classified and
// discarded so account details never reach the caller.
func Status(ctx context.Context, id string) string {
	if held(id) {
		return StopUnconfirmed
	}
	if fence, ok := fences[id]; ok {
		// A launch waits for this readback, so it sees any stop it could
		// not confirm.
		fence.RLock()
		defer fence.RUnlock()
	}
	state := status(ctx, id)
	if state == StopUnconfirmed {
		stuck.Store(id, true)
	}
	return state
}

func status(ctx context.Context, id string) string {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	switch id {
	case Claude:
		output, _, ok := observe(ctx, "claude", "auth", "status", "--json")
		if !ok {
			return output
		}
		var report struct {
			LoggedIn   *bool  `json:"loggedIn"`
			AuthMethod string `json:"authMethod"`
		}
		switch {
		case json.Unmarshal([]byte(output), &report) != nil || report.LoggedIn == nil:
			return Unconfirmed
		case !*report.LoggedIn:
			return SignedOut
		case report.AuthMethod == "":
			return Unconfirmed
		case report.AuthMethod == "claude.ai":
			return SignedIn
		default:
			return OtherCredential
		}
	case Codex:
		output, exit, ok := observe(ctx, "codex", append(codexStore[:len(codexStore):len(codexStore)], "login", "status")...)
		if !ok {
			return output
		}
		switch report := codexReport(output, exit); report {
		case SignedOut:
			// Codex reads one credential store at a time. A credential in
			// its configured store is reported so the operator is not told
			// an existing sign-in is absent.
			configured, exit, ok := observe(ctx, "codex", "login", "status")
			switch {
			case !ok && configured == StopUnconfirmed:
				return StopUnconfirmed
			case !ok:
				// The configured store may still hold a credential.
				return Unconfirmed
			}
			switch report := codexReport(configured, exit); {
			case report == SignedIn:
				return OtherStore
			case report == OtherCredential:
				// The configured store may keep this credential in auth.json,
				// which a keyring sign-in deletes.
				return withCredentialFile(report)
			case report != SignedOut:
				return report
			}
			// When Codex itself is configured for the keyring, both readbacks
			// read the keyring, and an earlier file-store sign-in goes unseen.
			// Its file's presence, never its contents, is checked here.
			return codexFileState()
		case SignedIn, OtherCredential:
			return withCredentialFile(report)
		default:
			return report
		}
	case Gemini:
		if info, err := os.Stat(antigravityApp); runtime.GOOS != "darwin" || err != nil || !info.IsDir() {
			return Missing
		}
		return AppManaged
	default:
		return Unconfirmed
	}
}

// codexReport classifies one `codex login status` run. Only the exact status
// lines Codex prints, each with the exit status it uses, are recognized: a
// diagnostic that merely contains a status phrase, or a status line with the
// wrong exit, reads as unconfirmed, because a signed-out reading skips the
// replacement confirmation.
func codexReport(output string, exit int) string {
	report := ""
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		var found string
		switch {
		case line == "Not logged in" && exit == 1:
			found = SignedOut
		case line == "Logged in using ChatGPT" && exit == 0:
			found = SignedIn
		case strings.HasPrefix(line, "Logged in using ") && exit == 0:
			found = OtherCredential
		case strings.Contains(line, "logged in") || strings.Contains(line, "Logged in"):
			// A status phrase on any other line, or with the wrong exit.
			return Unconfirmed
		default:
			continue
		}
		if report != "" {
			return Unconfirmed
		}
		report = found
	}
	if report == "" {
		return Unconfirmed
	}
	return report
}

// observe returns the command output, its exit status and true, or a status
// and false.
func observe(ctx context.Context, name string, args ...string) (string, int, bool) {
	path, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return Missing, 0, false
	}
	var output bytes.Buffer
	command := exec.CommandContext(ctx, path, args...)
	command.Dir, command.Env = "/", environment(name, false)
	command.WaitDelay = time.Second
	sink := &limited{buffer: &output}
	command.Stdout = sink
	if name == "claude" {
		// Claude emits JSON on stdout and can put warnings on stderr.
		command.Stderr = io.Discard
	} else {
		command.Stderr = command.Stdout
	}
	group, err := startHarness(command)
	if err != nil {
		return Unconfirmed, 0, false
	}
	// A signed-out harness can exit nonzero and still report its state.
	err = command.Wait()
	// A status command has no reason to leave anything running.
	if !group.stop() {
		return StopUnconfirmed, 0, false
	}
	var exited *exec.ExitError
	// Output past the cap was discarded, so what remains is not a complete
	// report and cannot be classified.
	if ctx.Err() != nil || sink.truncated || err != nil && (!errors.As(err, &exited) || !exited.Exited() || output.Len() == 0) {
		return Unconfirmed, 0, false
	}
	return output.String(), command.ProcessState.ExitCode(), true
}

// withCredentialFile adds the presence of a Codex file-store credential to
// a keyring report. A keyring sign-in also deletes that file, so the
// replacement warning, and the state its confirmation is bound to, must
// cover it as well.
func withCredentialFile(report string) string {
	switch codexFileState() {
	case UnreadFile:
		return map[string]string{SignedIn: SignedInWithFile, OtherCredential: OtherWithFile}[report]
	case SignedOut:
		return report
	default:
		return Unconfirmed
	}
}

// signedIn reports a subscription sign-in in the store the console uses.
func signedIn(state string) bool { return state == SignedIn || state == SignedInWithFile }

// codexFileState is SignedOut only when the Codex profile holds no auth.json.
func codexFileState() string {
	directory, ok := profileDirectory(Codex)
	if !ok {
		return Unconfirmed
	}
	if _, err := os.Lstat(filepath.Join(directory, "auth.json")); err == nil {
		return UnreadFile
	} else if !errors.Is(err, os.ErrNotExist) {
		return Unconfirmed
	}
	return SignedOut
}

// confirmInterval spaces status and group-membership readbacks while a login
// child outlives its launcher.
var confirmInterval = time.Second

// held reports whether a harness for this provider could not be confirmed
// stopped.
func held(id string) bool {
	_, ok := stuck.Load(id)
	return ok
}

// signInAllowed keeps the console from causing a plaintext credential write.
// Outside macOS, Claude Code can keep its OAuth tokens in a plaintext file,
// so only its status is read there.
func signInAllowed(goos, id string) bool {
	switch id {
	case Claude:
		return goos == "darwin"
	case Codex, Gemini:
		return true
	default:
		return false
	}
}

// Reservation is one provider's sign-in slot. It is taken before the status
// check that authorizes a sign-in and held until that sign-in ends, so no
// other sign-in for the provider, in this console or another, can start in
// between.
type Reservation struct {
	id   string
	lock *os.File
	once sync.Once
}

// Reserve claims id's sign-in slot in this process and, for a CLI harness, an
// exclusive lock on its vendor profile directory that every console run by
// this account honours. The lock ends with the process if it exits.
func Reserve(id string) (*Reservation, error) {
	if !signInAllowed(runtime.GOOS, id) {
		if id == Claude {
			return nil, ErrUnavailable
		}
		return nil, ErrUnknown
	}
	if held(id) {
		return nil, ErrStopUnconfirmed
	}
	if _, busy := pending.LoadOrStore(id, true); busy {
		return nil, ErrBusy
	}
	reservation := &Reservation{id: id}
	if id != Gemini {
		directory, ok := profileDirectory(id)
		if !ok {
			pending.Delete(id)
			return nil, ErrUnavailable
		}
		lock, err := lockProfile(directory)
		if err != nil {
			pending.Delete(id)
			return nil, err
		}
		reservation.lock = lock
	}
	return reservation, nil
}

// Release gives the slot back. It is safe to call more than once, and on nil.
// If a harness for the provider could not be confirmed stopped, by this
// sign-in or a status readback during it, the profile lock is kept for the
// rest of the process instead, so no other console starts a sign-in beside
// that harness; this console refuses the provider through the stop guard.
func (r *Reservation) Release() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		if r.lock != nil {
			// Decide after any status readback in flight has finished: one
			// may yet find a harness it cannot confirm stopped.
			fence := fences[r.id]
			fence.Lock()
			defer fence.Unlock()
			if held(r.id) {
				retainedMu.Lock()
				retained = append(retained, r.lock)
				retainedMu.Unlock()
			} else {
				// Closing the only descriptor releases the profile lock.
				_ = r.lock.Close()
			}
		}
		pending.Delete(r.id)
	})
}

// profileDirectory is the vendor profile a harness reads: its configured
// directory, or the default under the operator's home directory.
func profileDirectory(id string) (string, bool) {
	name, fallback := "CODEX_HOME", ".codex"
	if id == Claude {
		name, fallback = "CLAUDE_CONFIG_DIR", ".claude"
	}
	if value, ok := os.LookupEnv(name); ok && value != "" {
		return resolveProfile(name, value)
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", false
	}
	return filepath.Join(home, fallback), true
}

// StartLogin opens the vendor's own sign-in. Its arguments, streams and
// environment are fixed here and carry no input from the caller. It takes
// ownership of the reservation, which ends with the sign-in or when
// StartLogin fails. before is the status the caller read, and confirmed with
// the operator, while holding that reservation; StartLogin does not read it
// again. request is the operator's request: if it has ended by the moment of
// launch, nothing starts. The sign-in itself runs within parent.
func StartLogin(parent, request context.Context, reservation *Reservation, before string) (<-chan string, error) {
	if reservation == nil {
		return nil, ErrUnavailable
	}
	result, err := startLogin(parent, request, reservation, before)
	if err != nil {
		reservation.Release()
	}
	return result, err
}

func startLogin(parent, request context.Context, reservation *Reservation, before string) (<-chan string, error) {
	id := reservation.id
	var name string
	var args []string
	switch id {
	case Claude:
		name, args = "claude", []string{"auth", "login", "--claudeai"}
	case Codex:
		name, args = "codex", append(codexStore[:len(codexStore):len(codexStore)], "login")
	case Gemini:
		if Status(parent, Gemini) != AppManaged {
			return nil, ErrUnavailable
		}
		name, args = openCommand, []string{antigravityApp}
	default:
		return nil, ErrUnknown
	}
	path, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return nil, ErrUnavailable
	}
	// A CLI sign-in may have to prove every process in its group exited:
	// a replacement, a launcher that fails, and a confirmed Claude sign-in
	// all do. Check that membership can be read before anything launches.
	if id != Gemini {
		// Bound the probe and end it with the request: start holds the
		// console's shared prompt lock, so a stalled listing must not block
		// other providers.
		probe, stop := context.WithTimeout(request, inspectTimeout)
		ok := inspectable(probe)
		stop()
		if !ok {
			if request.Err() != nil {
				return nil, ErrAbandoned
			}
			return nil, ErrInspectionUnavailable
		}
	}
	// Unless the harness was known to be signed out, a later subscription
	// readback could describe the earlier credential, so it cannot confirm
	// this attempt.
	replacing := id != Gemini && before != SignedOut
	ctx, cancel := context.WithTimeout(parent, loginTimeout)
	command := exec.CommandContext(ctx, path, args...)
	command.Dir, command.Env = "/", environment(name, true)
	command.WaitDelay = time.Second
	// Wait for status readbacks in flight, then check the stop guard again:
	// one of them may have found a harness it could not confirm stopped
	// after this reservation was taken.
	fence := fences[id]
	fence.Lock()
	if held(id) {
		fence.Unlock()
		cancel()
		return nil, ErrStopUnconfirmed
	}
	if request.Err() != nil {
		// The operator abandoned the request while the launch waited.
		fence.Unlock()
		cancel()
		return nil, ErrAbandoned
	}
	group, err := startHarness(command)
	fence.Unlock()
	if err != nil {
		cancel()
		return nil, ErrUnavailable
	}
	result := make(chan string, 1)
	go func() {
		defer close(result)
		defer cancel()
		err := command.Wait()
		// A launcher can exit before the native login it started, and the
		// tracking pipe closing does not prove every child exited. Neither
		// vendor's status distinguishes a new sign-in from an earlier one,
		// so:
		//   - a new sign-in is confirmed only by a subscription readback,
		//     polled until the timeout; any other credential the harness
		//     reports is the earlier state, not this attempt's outcome;
		//   - a replacement is never confirmed by status. It ends as
		//     unconfirmed once the launcher's processes have all left the
		//     group, or expires at the timeout. Until then the provider stays
		//     reserved and the console can still stop the group.
		//   - a launcher that exits with an error is treated the same way:
		//     the error does not show that a child it started has stopped
		//     signing in.
		// After a confirmed or ended attempt the console stops only its
		// guardian, leaving any browser or child that closed the pipe alone.
		// A confirmed Claude sign-in is reported only once its group is
		// empty, so its credential-file check covers every writer.
		// At the timeout the whole group is stopped.
		confirmed, ended, writersEnded := false, false, true
		switch {
		case id == Gemini:
			group.settle(ctx, nil)
		case err != nil || replacing:
			group.settle(ctx, nil)
			ended = ctx.Err() == nil && group.drain(ctx)
		default:
			check := func() bool { return signedIn(Status(ctx, id)) }
			confirmed = group.settle(ctx, check)
			for !confirmed && ctx.Err() == nil && !held(id) {
				select {
				case <-ctx.Done():
				case <-time.After(confirmInterval):
					confirmed = check()
				}
			}
			if confirmed && id == Claude {
				// Claude Code can fall back to a plaintext credential file,
				// and the console's file check must not be acknowledged while
				// any harness process could still write it. Claude sign-in
				// runs only on macOS, where the browser it opens is not in
				// this group, so wait for the group to empty. If it has not
				// by the time limit, stop the group below instead.
				writersEnded = group.drain(ctx)
			}
		}
		var stopped bool
		if (confirmed && writersEnded) || ended {
			stopped = group.release()
		} else {
			stopped = group.stop()
		}
		var state string
		readback := ""
		read := func() string {
			if readback == "" {
				readback = Status(ctx, id)
			}
			return readback
		}
		switch {
		case !stopped:
		case confirmed && id == Claude && !signedIn(read()):
			// A credential writer that outlived the confirmation may have
			// changed the sign-in, so Claude is confirmed only by a readback
			// after its group ended. If the time limit has passed, that
			// readback cannot run, and the outcome stays unconfirmed.
			state = Unconfirmed
		case confirmed:
			state = "ready"
		case ctx.Err() != nil:
			state = "expired"
		case err != nil && !replacing && id != Gemini && signedIn(read()):
			// The launcher failed, but every process it started has exited
			// and the harness, signed out beforehand, now holds a
			// subscription.
			state = "ready"
		case err != nil && read() == Unconfirmed:
			// The harness cannot report its own state either, so it most
			// likely stopped before any sign-in began.
			state = HarnessError
		case err != nil:
			state = "failed"
		case id == Gemini:
			state = "opened"
		default:
			// The launcher finished, but nothing confirms this attempt.
			state = Unconfirmed
		}
		if !stopped {
			// Keep the provider unavailable rather than risk two harnesses.
			stuck.Store(id, true)
		}
		// Release waits for status readbacks in flight before it keeps or
		// unlocks the profile. The outcome is decided after it, on the same
		// view: a readback that could not confirm its harness stopped makes
		// this attempt stop-unconfirmed too.
		reservation.Release()
		if held(id) {
			state = StopUnconfirmed
		}
		result <- state
	}()
	return result, nil
}

// environment withholds provider keys and tokens the operator may have
// exported, so the harness reports and uses only its own stored sign-in.
// environment is the harness's whole environment. It is never nil: a nil
// environment would make os/exec pass on the console's own, including any
// exported provider keys.
func environment(harness string, interactive bool) []string {
	kept := []string{}
	for _, name := range environmentNames(runtime.GOOS, harness, interactive) {
		if value, ok := os.LookupEnv(name); ok {
			if value, ok = resolveProfile(name, value); ok {
				kept = append(kept, name+"="+value)
			}
		}
	}
	return kept
}

func environmentNames(goos, harness string, interactive bool) []string {
	names := []string{"HOME", "PATH", "USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL", "SHELL"}
	if goos == "linux" {
		// The harness reaches the session keyring over the session bus, for
		// status as well as sign-in.
		names = append(names, "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS")
		if interactive {
			// The vendor CLI uses the operator's desktop session to open the browser.
			names = append(names, "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_CURRENT_DESKTOP")
		}
	}
	switch harness {
	case "claude":
		names = append(names, "CLAUDE_CONFIG_DIR")
	case "codex":
		names = append(names, "CODEX_HOME")
	}
	return names
}

// profileDirectories name a vendor profile. The harness runs from "/", so a
// relative value is resolved against the console's own working directory.
var profileDirectories = map[string]bool{"CLAUDE_CONFIG_DIR": true, "CODEX_HOME": true}

func resolveProfile(name, value string) (string, bool) {
	if !profileDirectories[name] || value == "" || filepath.IsAbs(value) {
		return value, true
	}
	absolute, err := filepath.Abs(value)
	return absolute, err == nil
}

// limited keeps at most maxOutput bytes and records whether it discarded any.
type limited struct {
	buffer    *bytes.Buffer
	truncated bool
}

func (w *limited) Write(data []byte) (int, error) {
	if room := maxOutput - w.buffer.Len(); room < len(data) {
		w.buffer.Write(data[:max(room, 0)])
		w.truncated = true
		return len(data), nil
	}
	return w.buffer.Write(data)
}

var _ io.Writer = (*limited)(nil)
