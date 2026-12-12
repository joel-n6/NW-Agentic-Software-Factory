//go:build darwin && cgo && integration

package brokertransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSettingsDeliveryThroughDisposableKeychain(t *testing.T) {
	const original = "sk-synthetic-broker-key-abcdefghijklmnopqrstuvwxyz"
	const rotated = "sk-rotated-disposable-key-abcdefghijklmnopqrstuvwxyz"
	directory := t.TempDir()
	binary := filepath.Join(directory, "signed-fixture")
	keychain := filepath.Join(directory, "disposable.keychain")
	ctx := t.Context()
	build := exec.CommandContext(ctx, "/usr/bin/clang", "-Wall", "-Wextra", "-Werror", "-Wno-deprecated-declarations",
		"-DEXPORT_SYNTHETIC_KEY=1", "../brokervault/vault_darwin.c", "../brokervault/testdata/keychain_fixture.c",
		"-framework", "Security", "-framework", "CoreFoundation", "-o", binary)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build disposable Keychain fixture: %v\n%s", err, output)
	}
	sign := exec.CommandContext(ctx, "/usr/bin/codesign", "--force", "--sign", "-", "--options", "runtime",
		"--identifier", "org.nwagentic.software-factory.credential-broker", binary)
	if output, err := sign.CombinedOutput(); err != nil {
		t.Fatalf("sign disposable Keychain fixture: %v\n%s", err, output)
	}
	t.Cleanup(func() {
		_ = exec.Command(binary, "delete", keychain).Run()
	})
	action := func(operation string) {
		t.Helper()
		if err := exec.CommandContext(ctx, binary, operation, keychain).Run(); err != nil {
			t.Fatalf("disposable Keychain %s: %v", operation, err)
		}
	}
	read := func() ([]byte, error) {
		key, err := exec.CommandContext(ctx, binary, "read-synthetic", keychain).Output()
		if err != nil || (!bytes.Equal(key, []byte(original)) && !bytes.Equal(key, []byte(rotated))) {
			clear(key)
			return nil, errors.New("disposable Keychain fixture unavailable")
		}
		return key, nil
	}

	action("create")
	action("unlock")
	action("enroll")
	action("lock")
	if key, err := read(); len(key) != 0 || err == nil {
		clear(key)
		t.Fatal("locked Keychain returned a credential")
	}
	action("unlock")
	current := original
	var locked bool
	exerciseBrokerBudget(t, lunaCustodyTask(), custodyFixture{original: original, rotated: rotated,
		stage: func(key string) {
			if key == "" {
				action("lock")
				locked = true
				return
			}
			if locked {
				action("unlock")
				locked = false
			}
			if current == key {
				return
			}
			if current != original || key != rotated {
				t.Fatal("fixture attempted to restore an earlier credential")
			}
			action("delete")
			action("create")
			action("unlock")
			action("enroll-rotated")
			current = key
		},
		read:     read,
		dispatch: keychainSocketDispatch(t),
	})
	assertNoFixtureKeysOnDisk(t, [2]string{original, rotated}, keychain)
}

type fixtureUnixPeer struct{}

func keychainSocketDispatch(t *testing.T) func(*handler, *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "factory-custody-socket-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "gateway.sock")
	lima := os.Getenv("FACTORY_TEST_LIMA_CUSTODY_HOME")
	var guest *custodyGuest
	return func(h *handler, incoming *http.Request) *httptest.ResponseRecorder {
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		expected := h.peerUID
		h.peerUID = func(ctx context.Context) (uint32, bool) {
			uid, ok := ctx.Value(fixtureUnixPeer{}).(uint32)
			want, bound := expected(ctx)
			return uid, ok && bound && uid == want
		}
		server := &http.Server{
			Handler:           h,
			ReadHeaderTimeout: 2 * time.Second,
			ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
				raw, err := conn.(*net.UnixConn).SyscallConn()
				if err != nil {
					return ctx
				}
				var peer *unix.Xucred
				var lookupErr error
				if err := raw.Control(func(fd uintptr) {
					peer, lookupErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
				}); err != nil || lookupErr != nil || peer == nil {
					return ctx
				}
				return context.WithValue(ctx, fixtureUnixPeer{}, peer.Uid)
			},
		}
		done := make(chan struct{})
		go func() { defer close(done); _ = server.Serve(listener) }()
		defer func() { _ = server.Close(); <-done }()
		if lima != "" {
			if guest == nil {
				guest = startCustodyGuest(t, lima, path)
			}
			return guest.dispatch(t, incoming)
		}
		dialer := &net.Dialer{}
		client := &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", path)
			}},
		}
		defer client.CloseIdleConnections()
		request, err := http.NewRequestWithContext(t.Context(), incoming.Method, "http://fixture.invalid"+incoming.RequestURI, incoming.Body)
		if err != nil {
			t.Fatal(err)
		}
		request.Header, request.ContentLength = incoming.Header.Clone(), incoming.ContentLength
		reply, err := client.Do(request)
		if err != nil {
			t.Fatalf("fixture Unix socket failed: %v", err)
		}
		defer reply.Body.Close()
		out := httptest.NewRecorder()
		for name, values := range reply.Header {
			out.Header()[name] = values
		}
		out.WriteHeader(reply.StatusCode)
		if _, err := io.Copy(out, reply.Body); err != nil {
			t.Fatal(err)
		}
		return out
	}
}

type custodyGuest struct {
	in  io.WriteCloser
	out *json.Decoder
}

func startCustodyGuest(t *testing.T, lima, socket string) *custodyGuest {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-I", "testdata/lima_custody_relay.py", lima, socket)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer cancel()
		_ = in.Close()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Error("disposable guest relay did not close cleanly")
			}
		case <-time.After(20 * time.Second):
			cancel()
			<-done
			t.Error("disposable guest relay could not retire before its deadline")
		}
	})
	return &custodyGuest{in: in, out: json.NewDecoder(out)}
}

func (guest *custodyGuest) dispatch(t *testing.T, request *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	body, err := io.ReadAll(request.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(guest.in).Encode(struct {
		Body          []byte `json:"body"`
		Authorization string `json:"authorization"`
	}{body, request.Header.Get("Authorization")}); err != nil {
		t.Fatal("could not send the fixture request to the guest relay")
	}
	var response struct {
		Status  int
		Headers [][2]string
		Body    []byte
	}
	if err := guest.out.Decode(&response); err != nil || response.Status < 200 || response.Status > 599 {
		t.Fatalf("invalid disposable guest response (status %d)", response.Status)
	}
	out := httptest.NewRecorder()
	for _, header := range response.Headers {
		out.Header().Add(header[0], header[1])
	}
	out.WriteHeader(response.Status)
	_, _ = out.Write(response.Body)
	return out
}
