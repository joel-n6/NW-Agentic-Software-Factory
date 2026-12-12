package dashboard

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// A Settings change that stalls after its headers must not hold the
// connection and handler indefinitely.
func TestSettingsChangeBodyReadIsBounded(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	previous := settingsBodyTimeout
	settingsBodyTimeout = 200 * time.Millisecond
	t.Cleanup(func() { settingsBodyTimeout = previous })

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := listener.Addr().String()
	server := &httptest.Server{Listener: listener,
		Config: &http.Server{Handler: handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", nil, false, dir, nil, EvidenceSource{}, PreviewSource{})}}
	server.Start()
	defer server.Close()

	conn, err := net.Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Promise a body, then send none of it.
	if _, err := fmt.Fprintf(conn, "PUT /api/providers HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\n"+
		"Authorization: Bearer fixture-session\r\nContent-Type: application/json\r\nContent-Length: 64\r\n\r\n", host, host); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("stalled Settings body was not released: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 400 {
		t.Fatalf("stalled Settings body was accepted: %s", response.Status)
	}
}
