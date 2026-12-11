package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokervault"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"golang.org/x/sys/unix"
)

const maxEnrollmentKeyBytes = 500
const enrollmentWriteWindow = 8 * time.Second

var (
	enrollmentDirectory = regexp.MustCompile(`^nwfactory-connect-[A-Za-z0-9]{12}$`)
	errEnrollmentSocket = errors.New("credential enrollment requires the enrolled controller's private local socket")
	errEnrollmentFrame  = errors.New("credential enrollment received an invalid key frame")
	// A stalled or unreadable child may already have changed the item.
	errKeychainChangeUnconfirmed = errors.New("System Keychain change unconfirmed; retry")
)

// provisionSystemKeychain saves the key the enrolled controller's prompt
// sends. With replace, it first removes any saved item, so a different key
// can take its place.
func provisionSystemKeychain(socket string, replace bool) error {
	executable, err := verifiedRootSystemBroker()
	if err != nil {
		return err
	}
	broker, err := user.Lookup(account)
	if err != nil {
		return errEnrollmentSocket
	}
	uid, err := strconv.Atoi(broker.Uid)
	if err != nil || uid <= 0 {
		return errEnrollmentSocket
	}
	controller, err := enrolledController(base, uid)
	if err != nil {
		return err
	}
	if !validEnrollmentSocket(socket, uint64(controller)) {
		return errEnrollmentSocket
	}
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return errors.New("cannot disable credential enrollment core dumps")
	}

	deadline := time.Now().Add(5 * time.Second)
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(context.Background(), "unix", socket)
	if err != nil {
		return errEnrollmentSocket
	}
	defer conn.Close()
	peer, err := operator.ReadPeerUID(conn)
	if err != nil || peer != controller || conn.SetReadDeadline(deadline) != nil {
		return errEnrollmentSocket
	}
	var key [maxEnrollmentKeyBytes]byte
	defer clear(key[:])
	length, err := readEnrollmentFrame(conn, key[:])
	if err != nil {
		return err
	}
	result := boundedSystemEnrollment(executable, key[:length], enrollmentWriteWindow, replace)
	if conn.SetWriteDeadline(time.Now().Add(2*time.Second)) == nil {
		_, _ = conn.Write([]byte{enrollmentResultCode(result)})
	}
	return result
}

func verifiedRootSystemBroker() (string, error) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || os.Getuid() != 0 || os.Geteuid() != 0 {
		return "", errors.New("System Keychain enrollment requires macOS administrator approval")
	}
	executable, err := os.Executable()
	if err != nil || executable != filepath.Join(base, "factory-credential-broker") ||
		protectedInstallDirectory(base) != nil {
		return "", errors.New("use the administrator-installed credential broker")
	}
	info, err := os.Lstat(executable)
	if err != nil || !secureRegular(info, 0) || info.Mode().Perm() != 0755 ||
		brokervault.CheckFilesystemACL(executable, false) != nil {
		return "", errors.New("the installed credential broker has unsafe permissions")
	}
	system, err := systemKeychainMode(base)
	if err != nil || !system {
		return "", errors.New("the installed broker must be configured for System Keychain")
	}
	return executable, nil
}

func boundedSystemEnrollment(executable string, key []byte, window time.Duration, replace bool) error {
	command := "provision-system-worker"
	if replace {
		command = "provision-system-replace-worker"
	}
	return runBoundedEnrollmentCommand(executable, []string{command, strconv.Itoa(len(key))}, key, window)
}

// removeSystemKeychain deletes the broker's System Keychain item after
// administrator approval. The prompt sends nothing; an absent item counts as
// removed.
func removeSystemKeychain() error {
	executable, err := verifiedRootSystemBroker()
	if err != nil {
		return err
	}
	err = runBoundedEnrollmentCommand(executable, []string{"remove-system-worker"}, nil, enrollmentWriteWindow)
	if errors.Is(err, brokervault.ErrNoStoredKey) {
		return nil
	}
	return err
}

func removeSystemWorker(output io.Writer) error {
	if _, err := verifiedRootSystemBroker(); err != nil {
		return err
	}
	_, err := output.Write([]byte{enrollmentResultCode(brokervault.RemoveSystem())})
	return err
}

func runBoundedEnrollmentCommand(executable string, args []string, key []byte, window time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), window)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Stdin = bytes.NewReader(key)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	var response statusReply
	cmd.Stdout = &response
	if err := cmd.Run(); err != nil || ctx.Err() != nil || response.Len() != 1 {
		return errKeychainChangeUnconfirmed
	}
	switch response.Bytes()[0] {
	case 0:
		return nil
	case 2:
		return brokervault.ErrDifferentKey
	case 3:
		return brokervault.ErrAccessPolicy
	case 4:
		return brokervault.ErrNoStoredKey
	default:
		return errKeychainChangeUnconfirmed
	}
}

func provisionSystemWorker(lengthText string, input io.Reader, output io.Writer, replace bool) error {
	if _, err := verifiedRootSystemBroker(); err != nil {
		return err
	}
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return errors.New("cannot disable credential enrollment core dumps")
	}
	length, err := strconv.Atoi(lengthText)
	if err != nil || length < 1 || length > maxEnrollmentKeyBytes {
		return errEnrollmentFrame
	}
	var key [maxEnrollmentKeyBytes]byte
	defer clear(key[:])
	if _, err := io.ReadFull(input, key[:length]); err != nil {
		return errEnrollmentFrame
	}
	var extra [1]byte
	if _, err := input.Read(extra[:]); !errors.Is(err, io.EOF) {
		return errEnrollmentFrame
	}
	save := brokervault.EnrollSystem
	if replace {
		save = brokervault.ReplaceSystem
	}
	_, err = output.Write([]byte{enrollmentResultCode(save(key[:length]))})
	return err
}

func enrollmentResultCode(err error) byte {
	if err == nil {
		return 0
	}
	if errors.Is(err, brokervault.ErrDifferentKey) {
		return 2
	}
	if errors.Is(err, brokervault.ErrAccessPolicy) {
		return 3
	}
	if errors.Is(err, brokervault.ErrNoStoredKey) {
		return 4
	}
	return 1
}

func validEnrollmentSocket(socket string, controller uint64) bool {
	directory := filepath.Dir(socket)
	if filepath.Clean(socket) != socket || filepath.Base(socket) != "credential.sock" ||
		filepath.Dir(directory) != "/private/tmp" || !enrollmentDirectory.MatchString(filepath.Base(directory)) {
		return false
	}
	info, err := os.Lstat(directory)
	if err != nil || info.Mode() != os.ModeDir|0700 || !owned(info, controller) ||
		brokervault.CheckFilesystemACL(directory, false) != nil {
		return false
	}
	info, err = os.Lstat(socket)
	return err == nil && info.Mode() == os.ModeSocket|0600 && owned(info, controller) &&
		brokervault.CheckFilesystemACL(socket, false) == nil
}

// One big-endian length and an exact payload, followed by a write-side close.
// The caller owns and clears the entire buffer, including after a short read.
func readEnrollmentFrame(reader io.Reader, key []byte) (int, error) {
	var size [2]byte
	if _, err := io.ReadFull(reader, size[:]); err != nil {
		return 0, errEnrollmentFrame
	}
	length := int(binary.BigEndian.Uint16(size[:]))
	if length == 0 || length > len(key) {
		return 0, errEnrollmentFrame
	}
	if _, err := io.ReadFull(reader, key[:length]); err != nil {
		return 0, errEnrollmentFrame
	}
	if _, err := io.ReadFull(reader, size[:1]); !errors.Is(err, io.EOF) {
		return 0, errEnrollmentFrame
	}
	return length, nil
}
