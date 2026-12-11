package brokertransport

import (
	"bytes"
	"crypto/tls"
	"encoding/json/jsontext"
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
// reasons, known provider labels and the provider's request ID. It never holds
// messages, generated text, request content or credentials.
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

// Only these values reach the log. A provider could reflect request content in
// any other text, so syntax alone does not make a label safe to keep.
var (
	knownEvents = labels("error", "response.failed", "response.incomplete", "response.queued",
		"response.created", "response.in_progress", "response.completed",
		"response.output_item.added", "response.output_item.done",
		"response.content_part.added", "response.content_part.done",
		"response.output_text.delta", "response.output_text.done", "response.output_text.annotation.added",
		"response.refusal.delta", "response.refusal.done",
		"response.reasoning_text.delta", "response.reasoning_text.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
		"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done",
		"response.function_call_arguments.delta", "response.function_call_arguments.done")
	knownCodes = labels("invalid_api_key", "account_deactivated", "insufficient_quota", "billing_hard_limit_reached",
		"billing_not_active", "rate_limit_exceeded", "model_not_found", "unsupported_model", "missing_scope",
		"insufficient_permissions", "ip_not_authorized", "unsupported_country_region_territory",
		"invalid_value", "invalid_type", "invalid_prompt", "unsupported_value", "unsupported_parameter",
		"unknown_parameter", "missing_required_parameter", "integer_below_min_value", "integer_above_max_value",
		"context_length_exceeded", "max_output_tokens", "content_filter", "server_error", "server_overloaded")
	knownTypes = labels("invalid_request_error", "authentication_error", "permission_error", "insufficient_quota",
		"rate_limit_error", "requests", "tokens", "not_found_error", "server_error", "api_error")
	knownParams = labels("model", "input", "stream", "store", "service_tier", "max_output_tokens", "tools",
		"tool_choice", "parallel_tool_calls", "reasoning", "reasoning.effort", "text", "instructions")
	snapshotDate = regexp.MustCompile(`^-[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

func labels(values ...string) map[string]bool {
	known := make(map[string]bool, len(values))
	for _, value := range values {
		known[value] = true
	}
	return known
}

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

// clean replaces every provider-supplied value that is not known to be safe. A
// model must be a dated snapshot of the approved one. A request ID has the
// syntax that the worker also accepts and cannot repeat part of the credential.
func (f Failure) clean(key []byte, approvedModel string) Failure {
	snapshot, related := strings.CutPrefix(f.Model, approvedModel)
	for _, field := range []struct {
		value *string
		known bool
	}{
		{&f.Event, knownEvents[f.Event]}, {&f.Code, knownCodes[f.Code]},
		{&f.Type, knownTypes[f.Type]}, {&f.Param, knownParams[f.Param]},
		{&f.Model, related && snapshotDate.MatchString(snapshot)},
		{&f.RequestID, requestID.MatchString(f.RequestID) && !repeatsKey(f.RequestID, key)},
	} {
		if *field.value != "" && !field.known {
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
func (f *Failure) describe(object jsontext.Value) {
	var fields struct {
		Code  jsontext.Value `json:"code"`
		Type  jsontext.Value `json:"type"`
		Param jsontext.Value `json:"param"`
	}
	if object.Kind() == '{' && json.Unmarshal(object, &fields) == nil {
		f.Code, f.Type, f.Param = label(fields.Code), label(fields.Type), label(fields.Param)
	}
}

func label(value jsontext.Value) string {
	var text string
	if value.Kind() != '"' || json.Unmarshal(value, &text) != nil {
		return ""
	}
	return text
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
		Error jsontext.Value `json:"error"`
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
