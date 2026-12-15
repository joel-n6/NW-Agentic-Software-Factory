package brokertransport

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"regexp"
	"strings"
	"unicode"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
)

const maxArtifact = 8192

var (
	responseID = regexp.MustCompile(`^resp_[A-Za-z0-9_-]{1,120}$`)
	itemID     = regexp.MustCompile(`^msg_[A-Za-z0-9_-]{1,120}$`)
)

type providerEvent struct {
	Type     string         `json:"type"`
	Sequence *int           `json:"sequence_number"`
	Response *modelResponse `json:"response"`
	Item     *modelItem     `json:"item"`
	// An "error" event reports these fields at its top level.
	Code  jsontext.Value `json:"code"`
	Param jsontext.Value `json:"param"`
}

type modelResponse struct {
	ID        string      `json:"id"`
	Model     string      `json:"model"`
	Status    string      `json:"status"`
	CreatedAt int64       `json:"created_at"`
	Tier      string      `json:"service_tier"`
	Output    []modelItem `json:"output"`
	Usage     *usage      `json:"usage"`

	// These describe failures only. They stay raw so that they cannot change
	// which completed responses pass validation.
	Error      jsontext.Value `json:"error"`
	Incomplete jsontext.Value `json:"incomplete_details"`
}

type modelItem struct {
	ID      string       `json:"id"`
	Type    string       `json:"type"`
	Role    string       `json:"role"`
	Content []outputText `json:"content"`
}

type outputText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type usage struct {
	Input         *int64         `json:"input_tokens"`
	Output        *int64         `json:"output_tokens"`
	Total         *int64         `json:"total_tokens"`
	InputDetails  *inputDetails  `json:"input_tokens_details,omitempty"`
	OutputDetails *outputDetails `json:"output_tokens_details,omitempty"`
}

type inputDetails struct {
	Cached *int64 `json:"cached_tokens,omitempty"`
}

type outputDetails struct {
	Reasoning *int64 `json:"reasoning_tokens,omitempty"`
}

// Read the bounded stream completely before returning any bytes. Rebuild the
// native Responses frames from selected fields of the completed response.
func safeStream(raw, key []byte, permit brokerpolicy.Permit) ([]byte, error) {
	created, complete, err := readEvents(raw, permit.ObservedModel)
	if err != nil {
		return nil, err
	}
	if !responseID.MatchString(complete.ID) || complete.ID != created.ID ||
		complete.Status != "completed" || complete.CreatedAt < 0 {
		return nil, refuse("response_identity")
	}
	if complete.Tier != "" && complete.Tier != "default" {
		return nil, refuse("service_tier")
	}
	if !validUsage(complete.Usage, permit) {
		return nil, refuse("usage")
	}
	item, err := oneOutput(complete.Output)
	if err != nil {
		return nil, err
	}
	// Inspect the decoded fields as well as the wire bytes to catch a value
	// that was escaped in JSON or was spread over intermediate deltas.
	for _, field := range []string{complete.ID, complete.Model, item.ID, item.Content[0].Text} {
		if bytes.Contains([]byte(field), key) {
			return nil, refuse("credential_echo")
		}
	}
	return makeStream(complete, item)
}

func readEvents(raw []byte, observed string) (*modelResponse, *modelResponse, error) {
	var created, complete *modelResponse
	sequence := 0
	for frame := range bytes.SplitSeq(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), []byte("\n\n")) {
		event, err := decodeFrame(frame)
		if err != nil {
			return nil, nil, err
		}
		if event == nil {
			continue
		}
		if failure := providerFailure(event); failure != nil {
			return nil, nil, failure
		}
		if complete != nil || event.Sequence == nil || *event.Sequence != sequence ||
			(sequence == 0 && event.Type != "response.created") {
			return nil, nil, &streamFailure{Failure{Reason: "event_order", Event: event.Type}}
		}
		if event.Response != nil && event.Response.Model != observed {
			return nil, nil, &streamFailure{Failure{Reason: "model_mismatch", Model: event.Response.Model}}
		}
		sequence++
		switch event.Type {
		case "response.created":
			if created != nil || event.Response == nil {
				return nil, nil, refuse("event_fields")
			}
			created = event.Response
		case "response.completed":
			if event.Response == nil {
				return nil, nil, refuse("event_fields")
			}
			complete = event.Response
		case "response.output_item.added", "response.output_item.done":
			if event.Item == nil || (event.Item.Type != "message" && event.Item.Type != "reasoning") {
				return nil, nil, refuse("event_fields")
			}
		case "response.in_progress", "response.content_part.added", "response.content_part.done",
			"response.output_text.delta", "response.output_text.done",
			"response.reasoning_text.delta", "response.reasoning_text.done",
			"response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
			"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done":
		default:
			return nil, nil, &streamFailure{Failure{Reason: "unsupported_event", Event: event.Type}}
		}
	}
	if created == nil || complete == nil {
		return nil, nil, refuse("stream_incomplete")
	}
	return created, complete, nil
}

// providerFailure reports events in which the provider ends a stream without a
// completed response.
func providerFailure(event *providerEvent) error {
	f := Failure{Reason: "provider_event", Event: event.Type}
	switch event.Type {
	case "error":
		f.Code, f.Param = label(event.Code), label(event.Param)
	case "response.failed":
		if event.Response != nil {
			f.describe(event.Response.Error)
		}
	case "response.incomplete":
		if event.Response != nil {
			var details struct {
				Reason jsontext.Value `json:"reason"`
			}
			if event.Response.Incomplete.Kind() == '{' && json.Unmarshal(event.Response.Incomplete, &details) == nil {
				f.Code = label(details.Reason)
			}
		}
	default:
		return nil
	}
	return &streamFailure{f}
}

func decodeFrame(frame []byte) (*providerEvent, error) {
	var data, name []byte
	for line := range bytes.SplitSeq(frame, []byte("\n")) {
		switch {
		case len(line) == 0 || line[0] == ':':
		case data == nil && bytes.HasPrefix(line, []byte("data: ")):
			data = line[len("data: "):]
		case name == nil && bytes.HasPrefix(line, []byte("event: ")):
			name = line[len("event: "):]
		default:
			return nil, refuse("event_syntax")
		}
	}
	if data == nil && name == nil {
		return nil, nil
	}
	var event providerEvent
	if err := json.Unmarshal(data, &event); err != nil || (name != nil && string(name) != event.Type) {
		return nil, refuse("event_syntax")
	}
	return &event, nil
}

func validUsage(value *usage, permit brokerpolicy.Permit) bool {
	// The full reservation covers a response with unavailable usage.
	if value == nil {
		return true
	}
	if value.Input == nil || value.Output == nil || value.Total == nil ||
		*value.Input < 0 || *value.Input > permit.MaxInputTokens ||
		*value.Output < 0 || *value.Output > permit.MaxOutputTokens ||
		*value.Total < *value.Input || *value.Total-*value.Input != *value.Output {
		return false
	}
	return (value.InputDetails == nil || optionalUsageCount(value.InputDetails.Cached, *value.Input)) &&
		(value.OutputDetails == nil || optionalUsageCount(value.OutputDetails.Reasoning, *value.Output))
}

func optionalUsageCount(count *int64, total int64) bool {
	return count == nil || (*count >= 0 && *count <= total)
}

func oneOutput(items []modelItem) (modelItem, error) {
	var message modelItem
	for _, item := range items {
		if item.Type == "reasoning" {
			continue
		}
		if message.ID != "" || !itemID.MatchString(item.ID) || item.Type != "message" || item.Role != "assistant" ||
			len(item.Content) != 1 || item.Content[0].Type != "output_text" {
			return modelItem{}, refuse("output_item")
		}
		message = item
	}
	if message.ID == "" {
		return modelItem{}, refuse("output_item")
	}
	// Preserve all source whitespace except transport line endings. Bound
	// the original bytes before converting CRLF, and never truncate to fit.
	text := message.Content[0].Text
	if len(text) > maxArtifact {
		return modelItem{}, refuse("output_size")
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.Contains(text, "```") {
		return modelItem{}, refuse("output_fence")
	}
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return modelItem{}, refuse("output_control")
	}
	if strings.TrimSpace(text) == "" {
		return modelItem{}, refuse("output_empty")
	}
	if !strings.HasSuffix(text, "\n") {
		if len(text) == maxArtifact {
			return modelItem{}, refuse("output_size")
		}
		text += "\n"
	}
	message.Content[0].Text = text
	return message, nil
}

func makeStream(complete *modelResponse, message modelItem) ([]byte, error) {
	part := map[string]any{"type": "output_text", "text": message.Content[0].Text, "annotations": []any{}}
	output := map[string]any{"id": message.ID, "type": message.Type, "role": message.Role, "status": "completed",
		"content": []any{part}}
	inProgress := map[string]any{"id": complete.ID, "model": complete.Model, "object": "response",
		"created_at": complete.CreatedAt, "status": "in_progress", "output": []any{}}
	done := map[string]any{"id": complete.ID, "model": complete.Model, "object": "response",
		"created_at": complete.CreatedAt, "status": "completed", "output": []any{output}, "service_tier": "default"}
	if complete.Usage != nil {
		done["usage"] = complete.Usage
	}
	events := []map[string]any{
		{"type": "response.created", "response": inProgress},
		{"type": "response.output_item.done", "output_index": 0, "item": output},
		{"type": "response.completed", "response": done},
	}
	var stream bytes.Buffer
	for index, event := range events {
		event["sequence_number"] = index
		data, err := json.Marshal(event)
		if err != nil {
			return nil, errProvider
		}
		stream.WriteString("data: ")
		stream.Write(data)
		stream.WriteString("\n\n")
	}
	if stream.Len() > maxWorkerStream {
		return nil, errProvider
	}
	return stream.Bytes(), nil
}
