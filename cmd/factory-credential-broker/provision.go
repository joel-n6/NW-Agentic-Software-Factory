package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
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

var (
	enrollmentDirectory = regexp.MustCompile(`^nwfactory-connect-[A-Za-z0-9]{12}$`)
	errEnrollmentSocket = errors.New("credential enrollment requires the enrolled controller's private local socket")
	errEnrollmentFrame  = errors.New("credential enrollment received an invalid key frame")
)

func provisionSystemKeychain(socket string) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || os.Getuid() != 0 || os.Geteuid() != 0 {
		return errors.New("System Keychain enrollment requires macOS administrator approval")
	}
	executable, err := os.Executable()
	if err != nil || executable != filepath.Join(base, "factory-credential-broker") ||
		protectedInstallDirectory(base) != nil {
		return errors.New("use the administrator-installed credential broker")
	}
	info, err := os.Lstat(executable)
	if err != nil || !secureRegular(info, 0) || info.Mode().Perm() != 0755 ||
		brokervault.CheckFilesystemACL(executable, false) != nil {
		return errors.New("the installed credential broker has unsafe permissions")
	}
	system, err := systemKeychainMode(base)
	if err != nil || !system {
		return errors.New("the installed broker must be configured for System Keychain")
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
	result := brokervault.EnrollSystem(key[:length])
	if conn.SetWriteDeadline(time.Now().Add(2*time.Second)) == nil {
		_, _ = conn.Write([]byte{enrollmentResultCode(result)})
	}
	return result
}

func enrollmentResultCode(err error) byte {
	if err == nil {
		return 0
	}
	if errors.Is(err, brokervault.ErrDifferentKey) {
		return 2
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
