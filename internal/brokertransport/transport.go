package brokertransport

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json/jsontext"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	providerHost = "api.openai.com"
	providerAddr = providerHost + ":443"
	providerPath = "/v1/responses"
	providerURL  = "https://" + providerAddr + providerPath
	maxEnvelope  = 64 * 1024
	// Provider SSE repeats metadata per token and can include reasoning
	// events. Bound the whole exchange independently from the three
	// sanitized worker frames, even for a small generated file.
	maxProviderStream = 1 << 20
	maxWorkerStream   = 64 * 1024

	// The installed worker's HTTP reader allows six idle seconds and
	// newer Python versions limit interim responses to 100 per request.
	workerHeartbeat = 2 * time.Second
	exchangeLimit   = 3 * time.Minute
)

var (
	bearerSyntax = regexp.MustCompile(`^Bearer ([A-Za-z0-9_-]{43})$`)
	keySyntax    = regexp.MustCompile(`^sk-[A-Za-z0-9_-]{13,497}$`)
	dispatchID   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	requestID    = regexp.MustCompile(`^req_[A-Za-z0-9_-]{1,120}$`)
)

// New creates the OpenAI Responses endpoint for the broker's private listener.
// The listener resolves peerUID using kernel credentials for the Unix socket.
// The reservation supplies the exact forwarded body and its approved deadline.
// The optional report receives one sanitized record for each failed dispatch.
func New(reserve func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error), peerUID func(context.Context) (uint32, bool), readKey func() ([]byte, error), report func(Failure)) http.Handler {
	return &handler{reserve: reserve, peerUID: peerUID, readKey: readKey, report: report, upstream: providerTransport}
}

type handler struct {
	reserve  func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error)
	peerUID  func(context.Context) (uint32, bool)
	readKey  func() ([]byte, error)
	report   func(Failure)
	upstream func(netip.Addr) http.RoundTripper
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.RequestURI != providerPath {
		http.Error(w, "unknown broker operation", http.StatusNotFound)
		return
	}
	var uid uint32
	var identified bool
	if h.peerUID != nil {
		uid, identified = h.peerUID(r.Context())
	}
	if !identified || uid == 0 {
		http.Error(w, "missing broker peer identity", http.StatusForbidden)
		return
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	authorization := r.Header.Values("Authorization")
	if len(authorization) != 1 || !bearerSyntax.MatchString(authorization[0]) ||
		len(r.Header.Values("Content-Type")) != 1 || mediaType != "application/json" || len(r.Header.Values("Content-Encoding")) != 0 ||
		len(r.TransferEncoding) != 0 || r.ContentLength < 1 || r.ContentLength > maxEnvelope {
		http.Error(w, "invalid broker request", http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxEnvelope+1))
	envelope := jsontext.Value(body)
	if err != nil || int64(len(body)) != r.ContentLength || envelope.Kind() != '{' || !envelope.IsValid() {
		http.Error(w, "invalid broker request", http.StatusBadRequest)
		return
	}

	result := h.awaitDispatch(w, r, uid, authorization[0][len("Bearer "):], body)
	if r.Context().Err() != nil {
		return
	}
	if result.err != nil {
		switch result.err {
		case errNoApproval:
			http.Error(w, "provider dispatch was not authorized", http.StatusForbidden)
		case errKeychain:
			http.Error(w, "check enrollment and the approved provider connection; reservation retained", http.StatusServiceUnavailable)
		case errRejectedKey:
			http.Error(w, "provider rejected the enrolled credential; reservation retained", http.StatusBadGateway)
		default:
			http.Error(w, "provider result unavailable; any reservation retained", http.StatusBadGateway)
		}
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(result.stream)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Client-Request-Id", result.dispatchID)
	w.Header().Set("X-Request-Id", result.requestID)
	_, _ = w.Write(result.stream)
}

type dispatchResult struct {
	dispatchID string
	requestID  string
	stream     []byte
	err        error
}

func (h *handler) awaitDispatch(w http.ResponseWriter, r *http.Request, uid uint32, bearer string, body []byte) dispatchResult {
	ctx, cancel := context.WithTimeout(r.Context(), exchangeLimit)
	defer cancel()
	run := func() dispatchResult {
		if ctx.Err() != nil {
			return dispatchResult{err: errProvider}
		}
		permit, err := h.reserve(ctx, uid, bearer, body)
		if err != nil {
			return dispatchResult{err: errNoApproval}
		}
		if ctx.Err() != nil {
			return dispatchResult{err: errProvider}
		}
		requestID, stream, err := h.exchange(ctx, permit)
		return dispatchResult{dispatchID: permit.DispatchID, requestID: requestID, stream: stream, err: err}
	}
	if r.ProtoMajor != 1 || !r.ProtoAtLeast(1, 1) {
		return run()
	}

	heartbeat := time.NewTicker(workerHeartbeat)
	defer heartbeat.Stop()
	completed := make(chan dispatchResult, 1)
	go func() { completed <- run() }()
	for {
		select {
		case <-ctx.Done():
			return dispatchResult{err: errProvider}
		case answer := <-completed:
			if ctx.Err() != nil {
				return dispatchResult{err: errProvider}
			}
			return answer
		case <-heartbeat.C:
			if ctx.Err() == nil {
				// Python http.client skips 100 responses while waiting for
				// final headers. Only the handler goroutine uses the writer.
				w.WriteHeader(http.StatusContinue)
			}
		}
	}
}

var (
	errNoApproval  = errors.New("provider dispatch not authorized")
	errProvider    = errors.New("provider exchange unavailable")
	errKeychain    = errors.New("provider credential unavailable")
	errRejectedKey = errors.New("provider rejected credential")
)

func (h *handler) exchange(parent context.Context, permit brokerpolicy.Permit) (string, []byte, error) {
	ip, err := netip.ParseAddr(permit.PeerIPv4)
	if err != nil || !brokerpolicy.PublicIPv4(ip) || !dispatchID.MatchString(permit.DispatchID) ||
		len(permit.Body) == 0 || len(permit.Body) > maxEnvelope || permit.ObservedModel == "" ||
		permit.MaxInputTokens < 1 || permit.MaxOutputTokens < 1 {
		return "", nil, errProvider
	}
	// Bridge cancellation without copying request values such as HTTP trace
	// callbacks, which can see outbound authorization headers.
	deadline := permit.ExpiresAt
	if earlier, ok := parent.Deadline(); ok && earlier.Before(deadline) {
		deadline = earlier
	}
	base, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	ctx, expire := context.WithDeadline(base, deadline)
	defer expire()
	stop := context.AfterFunc(parent, func() { cancel(context.Cause(parent)) })
	defer stop()
	if parent.Err() != nil || ctx.Err() != nil {
		return "", nil, errProvider
	}
	key, err := h.readKey()
	defer clear(key)
	if err != nil || !keySyntax.Match(key) ||
		subtle.ConstantTimeCompare([]byte(contracts.SHA256(key)), []byte(permit.ConnectionSHA256)) != 1 {
		h.failed(permit, Failure{Reason: "credential_unavailable"})
		return "", nil, errKeychain
	}
	if parent.Err() != nil || ctx.Err() != nil {
		return "", nil, errProvider
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, providerURL, bytes.NewReader(permit.Body))
	if err != nil {
		return "", nil, errProvider
	}
	// A paid POST has one transport attempt. Prevent replay even if the
	// connection drops after part or all of the body reaches the provider.
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+string(key))
	req.Header.Set("X-Client-Request-Id", permit.DispatchID)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.upstream(ip).RoundTrip(req)
	if err != nil {
		h.failed(permit, noResponse(ctx, err))
		return "", nil, errProvider
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		h.failed(permit, rejection(ctx, resp))
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return "", nil, errRejectedKey
		}
		return "", nil, errProvider
	}

	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	ids := resp.Header.Values("X-Request-Id")
	if len(resp.Header.Values("Content-Type")) != 1 || mediaType != "text/event-stream" ||
		len(ids) != 1 || !requestID.MatchString(ids[0]) || bytes.Contains([]byte(ids[0]), key) ||
		len(resp.Header.Values("Content-Encoding")) != 0 {
		h.failed(permit, Failure{Reason: "response_headers", Status: resp.StatusCode})
		return "", nil, errProvider
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderStream+1))
	if err != nil || len(raw) > maxProviderStream || bytes.Contains(raw, key) || ctx.Err() != nil {
		h.failed(permit, badBody(ctx, err, len(raw) > maxProviderStream, resp.StatusCode))
		return "", nil, errProvider
	}
	stream, err := safeStream(raw, key, permit)
	if ctx.Err() != nil {
		return "", nil, errProvider
	}
	if err != nil {
		f := Failure{Reason: "response_result"}
		if refused, ok := errors.AsType[*streamFailure](err); ok {
			f = refused.Failure
		}
		f.Status = resp.StatusCode
		h.failed(permit, f)
	}
	return ids[0], stream, err
}

func (h *handler) failed(permit brokerpolicy.Permit, f Failure) {
	if h.report == nil {
		return
	}
	f = f.clean(permit.Model)
	f.Dispatch = permit.DispatchID
	h.report(f)
}

func providerTransport(peer netip.Addr) http.RoundTripper {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Transport{
		// An explicit transport avoids environment proxies and connection reuse.
		DisableCompression:     true,
		DisableKeepAlives:      true,
		TLSNextProto:           map[string]func(string, *tls.Conn) http.RoundTripper{},
		TLSClientConfig:        &tls.Config{ServerName: providerHost, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		MaxResponseHeaderBytes: 16 * 1024,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != providerAddr {
				return nil, errProvider
			}
			if !brokerpolicy.PublicIPv4(peer) {
				return nil, errProvider
			}
			return dialer.DialContext(ctx, "tcp4", net.JoinHostPort(peer.String(), "443"))
		},
	}
}
