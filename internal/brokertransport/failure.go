package brokertransport

import (
	"bytes"
	"crypto/tls"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Failure describes why a reserved dispatch returned no result. It holds fixed
// reasons and short provider labels that passed an allowlisted syntax. It never
// holds provider messages, generated text, request content or credentials.
type Failure struct {
	Dispatch  string
	Reason    string
	Status    int
	Event     string
	Code      string
	Type      string
	Param     string
	Model     string
	RequestID string
}

const (
	unrecognized   = "unrecognized"
	keyWindow      = 8
	maxErrorBody   = 16 * 1024
	errorBodyLimit = 2 * time.Second
)

var (
	labelSyntax = regexp.MustCompile(`^[a-z][a-z_.]{0,63}$`)
	modelSyntax = regexp.MustCompile(`^[a-z][a-z0-9.-]{0,63}$`)
)

func (f Failure) String() string {
	var line strings.Builder
	fmt.Fprintf(&line, "provider dispatch failed: dispatch=%s reason=%s", f.Dispatch, f.Reason)
	if f.Status != 0 {
		fmt.Fprintf(&line, " status=%d", f.Status)
	}
	for _, field := range []struct{ name, value string }{
		{"event", f.Event}, {"code", f.Code}, {"type", f.Type}, {"param", f.Param},
		{"model", f.Model}, {"request_id", f.RequestID},
	} {
		if field.value != "" {
			fmt.Fprintf(&line, " %s=%s", field.name, field.value)
		}
	}
	return line.String()
}

// clean drops every provider-supplied value that departs from its expected
// syntax or repeats part of the credential.
func (f Failure) clean(key []byte) Failure {
	for _, field := range []struct {
		value  *string
		syntax *regexp.Regexp
	}{
		{&f.Event, labelSyntax}, {&f.Code, labelSyntax}, {&f.Type, labelSyntax}, {&f.Param, labelSyntax},
		{&f.Model, modelSyntax}, {&f.RequestID, requestID},
	} {
		if *field.value != "" && (!field.syntax.MatchString(*field.value) || repeatsKey(*field.value, key)) {
			*field.value = unrecognized
		}
	}
	return f
}

func repeatsKey(value string, key []byte) bool {
	lower, secret := []byte(strings.ToLower(value)), bytes.ToLower(key)
	defer clear(secret)
	for start := 0; start+keyWindow <= len(secret); start++ {
		if bytes.Contains(lower, secret[start:start+keyWindow]) {
			return true
		}
	}
	return false
}

// describe copies the labels of a provider error object. It ignores the message
// and any value that is not a string.
func (f *Failure) describe(object any) {
	labels, _ := object.(map[string]any)
	f.Code, _ = labels["code"].(string)
	f.Type, _ = labels["type"].(string)
	f.Param, _ = labels["param"].(string)
}

// noResponse separates failures before response headers without copying the
// transport error text.
func noResponse(err error) Failure {
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return Failure{Reason: "tls_verification"}
	}
	if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
		return Failure{Reason: "timeout"}
	}
	return Failure{Reason: "no_response"}
}

// rejection reads a bounded error body for its labels. A slow or malformed body
// leaves the labels empty and cannot hold the dispatch open.
func rejection(resp *http.Response) Failure {
	f := Failure{Reason: "http_status", Status: resp.StatusCode, RequestID: resp.Header.Get("X-Request-Id")}
	expire := time.AfterFunc(errorBodyLimit, func() { resp.Body.Close() })
	defer expire.Stop()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
	defer clear(raw)
	var body struct {
		Error any `json:"error"`
	}
	if err == nil && len(raw) <= maxErrorBody && json.Unmarshal(raw, &body) == nil {
		f.describe(body.Error)
	}
	return f
}

// streamFailure keeps the reason for refusing a completed HTTP response.
type streamFailure struct{ Failure }

func (*streamFailure) Error() string { return errProvider.Error() }

func (*streamFailure) Unwrap() error { return errProvider }

func refuse(reason string) error { return &streamFailure{Failure{Reason: reason}} }
