package brokertransport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	dummyKey        = "sk-synthetic-fixture-only-abcdef012345"
	rotatedDummyKey = "sk-synthetic-fixture-rotated-abcdef012345"
	dummyBearer     = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	dummyController = 501
)

func fixturePeerUID(context.Context) (uint32, bool) { return dummyController, true }

const fixtureSSE = `event: response.created
data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_fixture","model":"gpt-6.2-sol"}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","sequence_number":1,"delta":"discarded projection fragment"}

event: response.completed
data: {"type":"response.completed","sequence_number":2,"response":{"id":"resp_fixture","model":"gpt-6.2-sol","status":"completed","service_tier":"default","output":[{"type":"reasoning","encrypted_content":"discarded reasoning"},{"id":"msg_fixture","type":"message","role":"assistant","content":[{"type":"output_text","text":"return value\n","annotations":[{"raw":"discarded metadata"}]}]}],"usage":{"input_tokens":27,"output_tokens":5,"total_tokens":32,"output_tokens_details":{"reasoning_tokens":1}}}}

`

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func permitForTest() brokerpolicy.Permit {
	return brokerpolicy.Permit{
		DispatchID: strings.Repeat("b", 64), ExpiresAt: time.Now().Add(10 * time.Second),
		Body: []byte(`{"model":"gpt-6.2-sol","stream":true}`), PeerIPv4: "8.8.8.8",
		Model: "gpt-6.2-sol", ObservedModel: "gpt-6.2-sol", MaxInputTokens: 32, MaxOutputTokens: 512,
		ConnectionSHA256: contracts.SHA256([]byte(dummyKey)),
	}
}

func requestForTest() *http.Request {
	r := httptest.NewRequest(http.MethodPost, providerPath, strings.NewReader(`{"native_worker_envelope":true}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+dummyBearer)
	return r
}

func responseForTest(status int, stream string) *http.Response {
	return &http.Response{
		StatusCode: status, Body: io.NopCloser(strings.NewReader(stream)),
		Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_fixture"}},
	}
}

func TestOnlyApprovedOperationUsesCredentialAndReturnsSafeStream(t *testing.T) {
	permit := permitForTest()
	var reserved, read, sent bool
	h := &handler{
		peerUID: fixturePeerUID,
		reserve: func(_ context.Context, uid uint32, bearer string, original []byte) (brokerpolicy.Permit, error) {
			reserved = true
			if uid != dummyController || bearer != dummyBearer || string(original) != `{"native_worker_envelope":true}` {
				t.Fatal("policy did not receive the authenticated UID, native envelope and launch credential")
			}
			return permit, nil
		},
		readKey: func() ([]byte, error) {
			if !reserved {
				t.Fatal("credential opened before durable reservation")
			}
			read = true
			return []byte(dummyKey), nil
		},
		upstream: func(peer netip.Addr) http.RoundTripper {
			if peer.String() != permit.PeerIPv4 {
				t.Fatal("transport did not receive the approved peer")
			}
			return roundTripFunc(func(req *http.Request) (*http.Response, error) {
				sent = true
				body, err := io.ReadAll(req.Body)
				req.Body.Close()
				if !read || err != nil || !bytes.Equal(permit.Body, body) || req.GetBody != nil ||
					httptrace.ContextClientTrace(req.Context()) != nil ||
					req.URL.String() != providerURL || req.Method != http.MethodPost ||
					req.Header.Get("Authorization") != "Bearer "+dummyKey ||
					req.Header.Get("X-Client-Request-Id") != permit.DispatchID ||
					req.Header.Get("Proxy-Authorization") != "" || req.Header.Get("Forwarded") != "" {
					t.Fatal("provider dispatch departed from the permit")
				}
				resp := responseForTest(http.StatusOK, fixtureSSE)
				resp.Header.Set("Set-Cookie", dummyKey)
				resp.Header.Set("X-Untrusted", dummyKey)
				return resp, nil
			})
		},
	}
	inbound := requestForTest()
	inbound.Header.Set("Proxy-Authorization", "Bearer "+dummyBearer)
	inbound.Header.Set("Forwarded", "host=other.example")
	inbound = inbound.WithContext(httptrace.WithClientTrace(inbound.Context(), &httptrace.ClientTrace{}))
	out := httptest.NewRecorder()
	h.ServeHTTP(out, inbound)
	if !sent || out.Code != http.StatusOK || out.Header().Get("X-Request-Id") != "req_fixture" ||
		out.Header().Get("X-Client-Request-Id") != permit.DispatchID ||
		len(out.Header().Values("Set-Cookie")) != 0 || len(out.Header().Values("X-Untrusted")) != 0 {
		t.Fatal("unexpected response status or metadata")
	}
	if !strings.Contains(out.Body.String(), "return value") || !strings.Contains(out.Body.String(), `"input_tokens":27`) ||
		strings.Contains(out.Body.String(), "discarded") || strings.Contains(out.Body.String(), dummyKey) {
		t.Fatal("response differs from the approved output fields")
	}
	if _, _, err := readEvents(out.Body.Bytes(), permit.ObservedModel); err != nil {
		t.Fatal("safe stream cannot be parsed by the normal event framing")
	}
}

func TestRefusedRequestsDoNotReadKey(t *testing.T) {
	for _, name := range []string{"path", "query", "method", "encoding", "duplicate bearer", "missing length", "missing identity", "zero UID", "malformed body", "policy"} {
		t.Run(name, func(t *testing.T) {
			h := &handler{
				peerUID: fixturePeerUID,
				reserve: func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error) {
					if name != "policy" {
						t.Fatal("malformed request reached reservation")
					}
					return brokerpolicy.Permit{}, brokerpolicy.ErrDenied
				},
				readKey: func() ([]byte, error) {
					t.Fatal("refused request read provider credential")
					return nil, nil
				},
			}
			input := requestForTest()
			switch name {
			case "path":
				input.RequestURI = "/v1/models"
			case "query":
				input.RequestURI += "?redirect=x"
			case "method":
				input.Method = http.MethodGet
			case "encoding":
				input.Header.Set("Content-Encoding", "gzip")
			case "duplicate bearer":
				input.Header.Add("Authorization", "Bearer "+dummyBearer)
			case "missing length":
				input.ContentLength = -1
			case "malformed body":
				input.Body = io.NopCloser(strings.NewReader("{"))
				input.ContentLength = 1
			case "missing identity":
				h.peerUID = func(context.Context) (uint32, bool) { return 0, false }
				input.Header.Set("X-Forwarded-UID", "501")
			case "zero UID":
				h.peerUID = func(context.Context) (uint32, bool) { return 0, true }
			}
			out := httptest.NewRecorder()
			h.ServeHTTP(out, input)
			if out.Code < 400 || out.Code >= 500 {
				t.Fatal("expected request rejection")
			}
		})
	}
}

func TestCanceledReservationDoesNotOpenVault(t *testing.T) {
	ctx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	calls := 0
	h := &handler{
		peerUID: fixturePeerUID,
		reserve: func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error) {
			calls++
			disconnect()
			return permitForTest(), nil
		},
		readKey: func() ([]byte, error) {
			t.Fatal("a late reservation opened the vault after disconnect")
			return nil, nil
		},
	}
	input := requestForTest().WithContext(ctx)
	// Exercise the same admission/dispatch function synchronously.
	input.Proto, input.ProtoMinor = "HTTP/1.0", 0
	out := httptest.NewRecorder()
	h.ServeHTTP(out, input)
	if calls != 1 || out.Body.Len() != 0 {
		t.Fatal("disconnected request was repeated or received a final response")
	}
}

func TestProviderFailuresRetainReservationAndNeverEchoSecrets(t *testing.T) {
	for _, name := range []string{"transport error", "redirect", "error response", "revoked key", "oversize", "escaped echo", "replay frame", "usage", "tool event", "wrong model"} {
		t.Run(name, func(t *testing.T) {
			reservations, attempts := 0, 0
			h := &handler{
				peerUID: fixturePeerUID,
				reserve: func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error) {
					reservations++
					return permitForTest(), nil
				},
				readKey: func() ([]byte, error) { return []byte(dummyKey), nil },
				upstream: func(netip.Addr) http.RoundTripper {
					return roundTripFunc(func(*http.Request) (*http.Response, error) {
						attempts++
						switch name {
						case "transport error":
							return nil, errors.New(dummyKey)
						case "redirect":
							resp := responseForTest(http.StatusTemporaryRedirect, dummyKey)
							resp.Header.Set("Location", "https://other.example/relay")
							return resp, nil
						case "error response":
							return responseForTest(http.StatusTooManyRequests, dummyKey), nil
						case "revoked key":
							return responseForTest(http.StatusUnauthorized, dummyKey), nil
						case "oversize":
							return responseForTest(http.StatusOK, strings.Repeat("x", maxProviderStream+1)), nil
						}
						body := fixtureSSE
						switch name {
						case "escaped echo":
							body = strings.Replace(body, "return value", `\u0073`+dummyKey[1:], 1)
						case "replay frame":
							body += fixtureSSE
						case "usage":
							body = strings.Replace(body, `"input_tokens":27`, `"input_tokens":127`, 1)
						case "tool event":
							body = strings.ReplaceAll(body, "response.output_text.delta", "response.function_call_arguments.done")
						case "wrong model":
							body = strings.Replace(body, `"model":"gpt-6.2-sol"`, `"model":"different"`, 1)
						}
						return responseForTest(http.StatusOK, body), nil
					})
				},
			}
			out := httptest.NewRecorder()
			h.ServeHTTP(out, requestForTest())
			if reservations != 1 || attempts != 1 || out.Code != http.StatusBadGateway ||
				strings.Contains(out.Body.String(), dummyKey) || !strings.Contains(out.Body.String(), "reservation retained") {
				t.Fatal("unsafe response or a mismatched dispatch count")
			}
			if name == "revoked key" && !strings.Contains(out.Body.String(), "rejected the enrolled credential") {
				t.Fatal("missing credential recovery status")
			}
		})
	}
}

func TestUnavailableKeychainStopsBeforeNetwork(t *testing.T) {
	h := &handler{
		peerUID: fixturePeerUID,
		reserve: func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error) {
			return permitForTest(), nil
		},
		readKey: func() ([]byte, error) { return nil, errors.New(dummyKey) },
		upstream: func(netip.Addr) http.RoundTripper {
			t.Fatal("unavailable Keychain reached the network")
			return nil
		},
	}
	out := httptest.NewRecorder()
	h.ServeHTTP(out, requestForTest())
	if out.Code != http.StatusServiceUnavailable || strings.Contains(out.Body.String(), dummyKey) ||
		!strings.Contains(out.Body.String(), "check enrollment") {
		t.Fatal("unavailable Keychain lacked safe recovery status")
	}
}

func TestPinnedPeerAndExpiryBeforeDispatch(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "192.168.10.5", "100.64.0.1", "169.254.169.254",
		"192.0.2.5", "198.18.0.1", "224.0.0.1", "240.0.0.1", "::ffff:8.8.8.8", ""} {
		t.Run("peer "+ip, func(t *testing.T) {
			h := &handler{
				peerUID: fixturePeerUID,
				reserve: func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error) {
					permit := permitForTest()
					permit.PeerIPv4 = ip
					return permit, nil
				},
				readKey: func() ([]byte, error) {
					t.Fatal("invalid peer opened the vault")
					return nil, nil
				},
			}
			out := httptest.NewRecorder()
			h.ServeHTTP(out, requestForTest())
			if out.Code != http.StatusBadGateway {
				t.Fatal("invalid peer was accepted")
			}
		})
	}

	t.Run("cancellation during credential read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h := &handler{
			peerUID: fixturePeerUID,
			reserve: func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error) {
				return permitForTest(), nil
			},
			readKey: func() ([]byte, error) { cancel(); return []byte(dummyKey), nil },
			upstream: func(netip.Addr) http.RoundTripper {
				t.Fatal("canceled permit dispatched a request")
				return nil
			},
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, requestForTest().WithContext(ctx))
		if out.Body.Len() != 0 {
			t.Fatal("broker wrote a final result to a canceled worker")
		}
	})
}

func TestProductionTransportDisallowsProxyAndUnpinnedDestination(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1")
	transport := providerTransport(netip.MustParseAddr("8.8.8.8")).(*http.Transport)
	if transport.Proxy != nil || !transport.DisableKeepAlives || transport.TLSClientConfig.InsecureSkipVerify ||
		transport.TLSClientConfig.ServerName != providerHost || transport.TLSNextProto == nil {
		t.Fatal("transport is not pinned to its direct TLS policy")
	}
	if conn, err := transport.DialContext(context.Background(), "tcp", "other.example:443"); !errors.Is(err, errProvider) || conn != nil {
		t.Fatal("transport allowed a different authority")
	}
}
