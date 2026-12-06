//go:build darwin && cgo

package brokervault

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestEnrollmentRestoresTerminalOnSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			master, tty := enrollmentPTY(t)
			original, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TIOCGETA)
			if err != nil {
				t.Fatal(err)
			}
			if original.Lflag&unix.ECHO == 0 {
				t.Fatal("disposable terminal did not start with echo enabled")
			}

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEnrollmentTerminalProcess$")
			child.Env = []string{"NW_FACTORY_BROKER_TERMINAL_TEST=1"}
			child.Stdin, child.Stdout, child.Stderr = tty, tty, tty
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				_ = child.Wait()
			}()

			deadline := time.Now().Add(3 * time.Second)
			output := make([]byte, 0, 64)
			poll := []unix.PollFd{{Fd: int32(master.Fd()), Events: unix.POLLIN}}
			for !bytes.Contains(output, []byte("key (hidden): ")) {
				if time.Now().After(deadline) {
					t.Fatal("terminal did not show its hidden prompt")
				}
				ready, err := unix.Poll(poll, 50)
				if errors.Is(err, unix.EINTR) || err == nil && ready == 0 {
					continue
				}
				if err != nil || poll[0].Revents&unix.POLLIN == 0 {
					t.Fatal("could not poll the disposable terminal")
				}
				var buffer [64]byte
				n, err := unix.Read(int(master.Fd()), buffer[:])
				if err != nil || n == 0 {
					t.Fatal("could not read the disposable terminal")
				}
				output = append(output, buffer[:n]...)
			}
			hidden, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TIOCGETA)
			if err != nil || hidden.Lflag&unix.ECHO != 0 {
				t.Fatal("credential prompt left terminal echo enabled")
			}
			if err := child.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := child.Wait(); err != nil {
				t.Fatalf("terminal cancellation did not exit cleanly: %v", err)
			}
			restored, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TIOCGETA)
			if err != nil || *restored != *original {
				t.Fatal("terminal settings were not restored on cancellation")
			}
		})
	}
}

func TestEnrollmentTerminalProcess(t *testing.T) {
	if os.Getenv("NW_FACTORY_BROKER_TERMINAL_TEST") != "1" {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	key, err := readTerminalKey(ctx, os.Stdin)
	stop()
	if key != nil || !errors.Is(err, context.Canceled) {
		clear(key)
		_, _ = io.WriteString(os.Stderr, "expected cancellation without key bytes\n")
		os.Exit(2)
	}
	os.Exit(0)
}

func TestCanceledEnrollmentDoesNotOpenTerminal(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Enroll(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled enrollment attempted setup: %v", err)
	}
}

func enrollmentPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close() })
	fd := int(master.Fd())
	for _, request := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(fd, request, 0); err != nil {
			t.Fatal(err)
		}
	}
	var path [128]byte
	if _, _, err := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&path[0]))); err != 0 {
		t.Fatal(err)
	}
	name, _, _ := bytes.Cut(path[:], []byte{0})
	tty, err := os.OpenFile(string(name), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	return master, tty
}
