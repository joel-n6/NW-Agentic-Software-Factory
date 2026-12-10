package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSystemReadinessBeforeFunding(t *testing.T) {
	reads := 0
	control := withCredentialStatus(noSpendingPolicy, func() ([]byte, error) {
		reads++
		return []byte("synthetic fixture"), nil
	})
	for _, target := range []struct {
		handler http.Handler
		method  string
		path    string
		want    int
	}{
		{noSpendingPolicy, http.MethodPost, "/v1/responses", http.StatusServiceUnavailable},
		{control, http.MethodPost, "/v1/control/revoke", http.StatusServiceUnavailable},
		{control, http.MethodGet, credentialStatusPath, http.StatusNoContent},
	} {
		request := httptest.NewRequest(target.method, target.path, nil)
		request = request.WithContext(context.WithValue(request.Context(), brokerPeerKey{}, uint32(502)))
		response := httptest.NewRecorder()
		target.handler.ServeHTTP(response, request)
		if response.Code != target.want || response.Body.Len() != 0 {
			t.Fatalf("%s: expected an empty %d response, got %d", target.path, target.want, response.Code)
		}
	}
	if reads != 1 {
		t.Fatalf("only readiness may read the credential, got %d reads", reads)
	}
}

func TestStalledCredentialProbeLeavesControlAvailable(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	finishProbe := func() { releaseOnce.Do(func() { close(release) }) }
	handler := withCredentialStatus(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), func() ([]byte, error) {
		close(entered)
		<-release
		return []byte("synthetic fixture"), nil
	})
	request := func(path string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		return r.WithContext(context.WithValue(r.Context(), brokerPeerKey{}, uint32(502)))
	}
	first := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request(credentialStatusPath))
		first <- w.Code
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first Keychain probe did not start")
	}
	defer finishProbe()
	for i := 0; i < 4; i++ {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request(credentialStatusPath))
		if w.Code != http.StatusConflict || w.Body.Len() != 0 {
			t.Fatalf("overlapping probe returned %d with %d body bytes", w.Code, w.Body.Len())
		}
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, request("/v1/control/revoke"))
	if w.Code != http.StatusNoContent {
		t.Fatalf("control handler blocked behind Keychain probe: %d", w.Code)
	}
	finishProbe()
	select {
	case status := <-first:
		if status != http.StatusNoContent {
			t.Fatalf("first probe returned %d", status)
		}
	case <-time.After(time.Second):
		t.Fatal("first probe did not finish")
	}
}

func TestStalledReadinessSocketLeavesCancellationConnections(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("readiness requires a non-root controller")
	}
	dir := unixRuntime(t)
	entered := make(chan struct{})
	statusRelease := make(chan struct{})
	closuresStarted := make(chan struct{}, 4)
	closuresRelease := make(chan struct{})
	var statusOnce, closureOnce sync.Once
	finishStatus := func() { statusOnce.Do(func() { close(statusRelease) }) }
	finishClosures := func() { closureOnce.Do(func() { close(closuresRelease) }) }
	defer finishStatus()
	defer finishClosures()
	readiness := withCredentialStatus(http.NotFoundHandler(), func() ([]byte, error) {
		close(entered)
		<-statusRelease
		return []byte("synthetic fixture"), nil
	})
	control := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		closuresStarted <- struct{}{}
		<-closuresRelease
		w.WriteHeader(http.StatusNoContent)
	})
	cancel, done := startBrokerEndpoints(t, dir, http.NotFoundHandler(), control, readiness)
	defer func() { cancel(); waitStopped(t, done) }()
	readinessPath := filepath.Join(dir, readinessName)
	status := make(chan error, 1)
	go func() {
		client := unixClient(readinessPath)
		defer client.CloseIdleConnections()
		response, err := client.Get("http://broker.invalid" + credentialStatusPath)
		if err == nil {
			response.Body.Close()
		}
		status <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Keychain probe did not enter the readiness socket")
	}
	// These clients occupy the remainder of the readiness listener's slots.
	for i := 0; i < 3; i++ {
		conn, err := net.Dial("unix", readinessPath)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: broker.invalid\r\n")); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan int, 4)
	for i := 0; i < 4; i++ {
		go func() {
			client := unixClient(filepath.Join(dir, controlName))
			defer client.CloseIdleConnections()
			response, err := client.Post("http://broker.invalid"+revokePath, "application/json", nil)
			if err != nil {
				results <- 0
				return
			}
			response.Body.Close()
			results <- response.StatusCode
		}()
	}
	for i := 0; i < 4; i++ {
		select {
		case <-closuresStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("four cancellation requests could not enter while readiness stalled")
		}
	}
	finishClosures()
	for i := 0; i < 4; i++ {
		if code := <-results; code != http.StatusNoContent {
			t.Fatalf("cancellation returned %d", code)
		}
	}
	finishStatus()
	if err := <-status; err != nil {
		t.Fatalf("readiness did not finish: %v", err)
	}
}

func TestCredentialStatusReadsOnlyForAuthenticatedController(t *testing.T) {
	const fixture = "sk-synthetic-credential-that-must-not-be-exported"
	for _, row := range []struct {
		name, method, path string
		uid                uint32
		unavailable        bool
		want, reads        int
	}{
		{"readable", "GET", credentialStatusPath, 502, false, 204, 1},
		{"locked", "GET", credentialStatusPath, 502, true, 503, 1},
		{"unidentified", "GET", credentialStatusPath, 0, false, 403, 0},
		{"other method", "POST", credentialStatusPath, 502, false, 400, 0},
		{"unrecognized path", "GET", credentialStatusPath + "/other", 502, false, 404, 0},
	} {
		t.Run(row.name, func(t *testing.T) {
			var reads int
			key := []byte(fixture)
			handler := withCredentialStatus(http.NotFoundHandler(), func() ([]byte, error) {
				reads++
				if row.unavailable {
					return key, errors.New(fixture)
				}
				return key, nil
			})
			request := httptest.NewRequest(row.method, row.path, nil)
			request = request.WithContext(context.WithValue(request.Context(), brokerPeerKey{}, row.uid))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != row.want || reads != row.reads ||
				row.path == credentialStatusPath && response.Body.Len() != 0 ||
				bytes.Contains(response.Body.Bytes(), []byte(fixture)) {
				t.Fatalf("unexpected credential status: %d, reads %d, body bytes %d", response.Code, reads, response.Body.Len())
			}
			if reads > 0 && !bytes.Equal(key, make([]byte, len(key))) {
				t.Fatal("credential bytes were not cleared")
			}
		})
	}
}
