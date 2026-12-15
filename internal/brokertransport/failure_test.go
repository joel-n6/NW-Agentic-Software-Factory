package brokertransport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
)

// dispatchForTest returns the worker's response and every reported record.
func dispatchForTest(readKey func() ([]byte, error), reply func() (*http.Response, error)) (*httptest.ResponseRecorder, []string) {
	var records []string
	h := &handler{
		peerUID: fixturePeerUID,
		reserve: func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error) {
			return permitForTest(), nil
		},
		readKey: readKey,
		report:  func(f Failure) { records = append(records, f.String()) },
		upstream: func(netip.Addr) http.RoundTripper {
			return roundTripFunc(func(*http.Request) (*http.Response, error) { return reply() })
		},
	}
	out := httptest.NewRecorder()
	h.ServeHTTP(out, requestForTest())
	return out, records
}

func fixtureKey() ([]byte, error) { return []byte(dummyKey), nil }

func errorBody(status int, body string) func() (*http.Response, error) {
	return func() (*http.Response, error) {
		resp := responseForTest(status, body)
		resp.Header.Set("Content-Type", "application/json")
		return resp, nil
	}
}

func stream(body string) func() (*http.Response, error) {
	return func() (*http.Response, error) { return responseForTest(http.StatusOK, body), nil }
}

func TestFailureRecordExplainsProviderRefusal(t *testing.T) {
	created := strings.SplitAfter(fixtureSSE, "\n\n")[0]
	for _, test := range []struct {
		name, want string
		reply      func() (*http.Response, error)
	}{
		{"quota", "reason=http_status status=429 code=insufficient_quota type=insufficient_quota",
			errorBody(429, `{"error":{"message":"private detail","type":"insufficient_quota","param":null,"code":"insufficient_quota"}}`)},
		{"key", "reason=http_status status=401 code=invalid_api_key type=invalid_request_error",
			errorBody(401, `{"error":{"message":"Incorrect API key provided: `+dummyKey+`","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`)},
		{"parameter", "reason=http_status status=400 type=invalid_request_error param=max_output_tokens",
			errorBody(400, `{"error":{"message":"private detail","type":"invalid_request_error","param":"max_output_tokens","code":null}}`)},
		{"plain body", "reason=http_status status=502", errorBody(502, "<html>private detail</html>")},
		{"failed event", "reason=provider_event status=200 event=response.failed code=server_error",
			stream(created + `data: {"type":"response.failed","sequence_number":1,"response":{"id":"resp_fixture","model":"gpt-6.2-sol","error":{"code":"server_error","message":"private detail"}}}` + "\n\n")},
		{"error event", "reason=provider_event status=200 event=error code=insufficient_quota",
			stream(`data: {"type":"error","code":"insufficient_quota","message":"private detail","param":null}` + "\n\n")},
		{"output limit", "reason=provider_event status=200 event=response.incomplete code=max_output_tokens",
			stream(created + `data: {"type":"response.incomplete","sequence_number":1,"response":{"id":"resp_fixture","model":"gpt-6.2-sol","incomplete_details":{"reason":"max_output_tokens"}}}` + "\n\n")},
		{"model", "reason=model_mismatch status=200 model=gpt-6.2-sol-2026-11-01",
			stream(strings.ReplaceAll(fixtureSSE, `"model":"gpt-6.2-sol"`, `"model":"gpt-6.2-sol-2026-11-01"`))},
		{"control", "reason=output_control status=200", stream(strings.Replace(fixtureSSE, `return value\n`, `private detail\u0000`, 1))},
		{"transport", "reason=no_response", func() (*http.Response, error) { return nil, errors.New(dummyKey) }},
		{"timeout", "reason=timeout", func() (*http.Response, error) { return nil, context.DeadlineExceeded }},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, records := dispatchForTest(fixtureKey, test.reply)
			want := "provider dispatch failed: dispatch=" + permitForTest().DispatchID + " " + test.want
			if len(records) != 1 || records[0] != want {
				t.Fatalf("got %q, want %q", records, want)
			}
			if out.Code != http.StatusBadGateway || strings.Contains(out.Body.String(), "reason=") {
				t.Fatalf("diagnostics changed the worker response: %d %q", out.Code, out.Body.String())
			}
		})
	}
}

func TestFailureRecordRejectsUntrustedValues(t *testing.T) {
	for _, value := range []string{
		dummyKey, strings.ToUpper(dummyKey), dummyKey[3:20], "synthetic_" + dummyKey[13:21], "a b", "line\\nbreak", "Private Detail",
		strings.Repeat("a", 65), "unsafe=value", "caf\u00e9", "private_request_text", "gpt-6.2-sol-private",
	} {
		for _, reply := range []func() (*http.Response, error){
			errorBody(400, `{"error":{"code":"`+value+`","type":"`+value+`","param":"`+value+`"}}`),
			stream(`data: {"type":"` + value + `"}` + "\n\n"),
			stream(strings.ReplaceAll(fixtureSSE, `"model":"gpt-6.2-sol"`, `"model":"`+value+`"`)),
		} {
			_, records := dispatchForTest(fixtureKey, reply)
			if len(records) != 1 || !strings.Contains(records[0], "="+unrecognized) && !strings.Contains(records[0], "reason=credential_echo") ||
				strings.ContainsAny(records[0], "\r\n") {
				t.Fatalf("value was not replaced: %q", records)
			}
			lower := strings.ToLower(records[0])
			for start := range len(dummyKey) - 7 {
				if strings.Contains(lower, dummyKey[start:start+8]) {
					t.Fatal("record repeats part of the credential")
				}
			}
			if strings.Contains(lower, "private") {
				t.Fatal("record repeats provider text")
			}
		}
	}
}

func TestPinnedSnapshotDriftNamesReturnedModel(t *testing.T) {
	permit := permitForTest()
	permit.ObservedModel += "-2026-10-01"
	var got Failure
	(&handler{report: func(f Failure) { got = f }}).failed(permit, Failure{Reason: "model_mismatch", Model: permit.Model + "-2026-11-01"})
	if got.Model != permit.Model+"-2026-11-01" {
		t.Fatalf("snapshot drift was hidden: %q", got.Model)
	}
}

func TestDiagnosticFieldsCannotRejectCompletedStream(t *testing.T) {
	for _, value := range []string{`1e400`, `{"reason":1e400,"code":[1e400]}`, `"text"`, `null`} {
		body := strings.ReplaceAll(fixtureSSE, `"model":`, `"error":`+value+`,"incomplete_details":`+value+`,"model":`)
		body = strings.ReplaceAll(body, `"sequence_number":`, `"code":`+value+`,"param":`+value+`,"sequence_number":`)
		if out, records := dispatchForTest(fixtureKey, stream(body)); out.Code != http.StatusOK || len(records) != 0 {
			t.Fatalf("unused field %s rejected a completed stream: %d %q", value, out.Code, records)
		}
	}
}

func TestOnlyFailedDispatchesAreRecorded(t *testing.T) {
	if out, records := dispatchForTest(fixtureKey, stream(fixtureSSE)); out.Code != http.StatusOK || len(records) != 0 {
		t.Fatalf("successful dispatch was recorded: %d %q", out.Code, records)
	}
	out, records := dispatchForTest(func() ([]byte, error) { return nil, errors.New(dummyKey) }, nil)
	if out.Code != http.StatusServiceUnavailable || len(records) != 1 || !strings.HasSuffix(records[0], " reason=credential_unavailable") {
		t.Fatalf("unavailable credential was not recorded: %d %q", out.Code, records)
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestRefusedBodyNamesItsCause(t *testing.T) {
	for reason, read := range map[string]func(context.Context) io.Reader{
		"timeout": func(ctx context.Context) io.Reader {
			return readFunc(func([]byte) (int, error) { <-ctx.Done(); return 0, ctx.Err() })
		},
		"response_interrupted": func(context.Context) io.Reader {
			return readFunc(func([]byte) (int, error) { return 0, errors.New(dummyKey) })
		},
		"response_size":   func(context.Context) io.Reader { return strings.NewReader(strings.Repeat("x", maxProviderStream+1)) },
		"credential_echo": func(context.Context) io.Reader { return strings.NewReader(dummyKey) },
	} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var got []Failure
				h := &handler{
					readKey: fixtureKey, report: func(f Failure) { got = append(got, f) },
					upstream: func(netip.Addr) http.RoundTripper {
						return roundTripFunc(func(r *http.Request) (*http.Response, error) {
							resp := responseForTest(http.StatusOK, "")
							resp.Body = io.NopCloser(read(r.Context()))
							return resp, nil
						})
					},
				}
				if _, _, err := h.exchange(t.Context(), permitForTest()); err == nil || len(got) != 1 || got[0].Reason != reason || got[0].Status != 200 {
					t.Fatalf("unexpected record: %+v, %v", got, err)
				}
			})
		})
	}
}

func TestExpiredWorkerRequestIsRecordedAsTimeout(t *testing.T) {
	for _, headers := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var got Failure
			h := &handler{
				readKey: fixtureKey, report: func(f Failure) { got = f },
				upstream: func(netip.Addr) http.RoundTripper {
					return roundTripFunc(func(r *http.Request) (*http.Response, error) {
						wait := readFunc(func([]byte) (int, error) { <-r.Context().Done(); return 0, r.Context().Err() })
						if !headers {
							_, err := wait.Read(nil)
							return nil, err
						}
						resp := responseForTest(http.StatusOK, "")
						resp.Body = io.NopCloser(wait)
						return resp, nil
					})
				},
			}
			if _, _, err := h.exchange(parent, permitForTest()); err == nil || got.Reason != "timeout" {
				t.Fatalf("expired request was recorded as %q: %v", got.Reason, err)
			}
		})
	}
}

func TestStalledErrorBodyKeepsCredentialRejectionNearDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got Failure
		permit := permitForTest()
		permit.ExpiresAt = time.Now().Add(errorBodyLimit / 2)
		h := &handler{
			readKey: fixtureKey, report: func(f Failure) { got = f },
			upstream: func(netip.Addr) http.RoundTripper {
				return roundTripFunc(func(*http.Request) (*http.Response, error) {
					resp := responseForTest(http.StatusUnauthorized, "")
					resp.Body = stalledBody{make(chan struct{})}
					return resp, nil
				})
			},
		}
		begin := time.Now()
		_, _, err := h.exchange(t.Context(), permit)
		if err != errRejectedKey || got.Status != http.StatusUnauthorized || time.Since(begin) != 0 {
			t.Fatalf("diagnostics delayed the credential rejection: %v %+v after %s", err, got, time.Since(begin))
		}
	})
}

type stalledBody struct{ closed chan struct{} }

func (b stalledBody) Read([]byte) (int, error) { <-b.closed; return 0, io.ErrClosedPipe }

func (b stalledBody) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}

func TestStalledErrorBodyDoesNotHoldDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		begin := time.Now()
		_, records := dispatchForTest(fixtureKey, func() (*http.Response, error) {
			resp := responseForTest(http.StatusTooManyRequests, "")
			resp.Body = stalledBody{make(chan struct{})}
			return resp, nil
		})
		if len(records) != 1 || !strings.Contains(records[0], "status=429") || time.Since(begin) > errorBodyLimit {
			t.Fatalf("stalled body delayed or lost the record: %q after %s", records, time.Since(begin))
		}
	})
}
