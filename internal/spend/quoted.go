package spend

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

// ReviewedQuote is an operator-attested upper bound for the exact text-only
// Responses projection. Rates are integer micro-USD per million tokens, with
// the maximum applicable service tier and context-band rates already selected.
// The cache-write rate is all-in, including any separate input surcharge.
// Externally acquired price and token-count evidence stays outside the ledger.
type ReviewedQuote struct {
	SchemaVersion                int       `json:"schema_version"`
	HostRouteSHA256              string    `json:"host_route_sha256"`
	TLSPeerPolicySHA256          string    `json:"tls_peer_policy_sha256"`
	ProjectedRequestSHA256       string    `json:"projected_request_sha256"`
	PricingEvidenceSHA256        string    `json:"pricing_evidence_sha256"`
	Model                        string    `json:"model"`
	MaxInputTokens               int64     `json:"max_input_tokens"`
	MaxOutputTokens              int64     `json:"max_output_tokens"`
	Dispatches                   int       `json:"dispatches"`
	InputMicroUSDPerMillion      int64     `json:"input_micro_usd_per_million"`
	CacheWriteMicroUSDPerMillion int64     `json:"cache_write_micro_usd_per_million"`
	OutputMicroUSDPerMillion     int64     `json:"output_micro_usd_per_million"`
	ExpiresAt                    time.Time `json:"expires_at"`
}

func (q ReviewedQuote) worstCase() (int64, error) {
	return q.worstCaseFor(contracts.CodexSmokeModel)
}

func (q ReviewedQuote) worstCaseFor(model string) (int64, error) {
	if q.SchemaVersion != version || q.Model != model || q.Dispatches != 1 ||
		q.MaxInputTokens < 1 || q.MaxOutputTokens != contracts.ReviewedOutputTokenLimit || q.InputMicroUSDPerMillion < 1 ||
		q.CacheWriteMicroUSDPerMillion < 1 || q.OutputMicroUSDPerMillion < 1 || q.ExpiresAt.IsZero() || q.ExpiresAt.Location() != time.UTC ||
		!contracts.IsDigest(q.HostRouteSHA256) || !contracts.IsDigest(q.TLSPeerPolicySHA256) ||
		!contracts.IsDigest(q.ProjectedRequestSHA256) || !contracts.IsDigest(q.PricingEvidenceSHA256) {
		return 0, errors.New("invalid reviewed Responses price bound")
	}
	const maxAmount = 1<<63 - 1
	inputRate := max(q.InputMicroUSDPerMillion, q.CacheWriteMicroUSDPerMillion)
	if q.MaxOutputTokens > maxAmount/q.OutputMicroUSDPerMillion {
		return 0, errors.New("reviewed price bound overflows")
	}
	output := q.MaxOutputTokens * q.OutputMicroUSDPerMillion
	if q.MaxInputTokens > (maxAmount-output)/inputRate {
		return 0, errors.New("reviewed price bound overflows")
	}
	const million = 1_000_000
	return 1 + (q.MaxInputTokens*inputRate+output-1)/million, nil
}

func (q ReviewedQuote) matchesPublicTask(task PublicTaskProjection) error {
	if task.Binding.EffectiveModel() != contracts.CodexSmokeModel || q.ProjectedRequestSHA256 != task.RequestSHA256 {
		return errors.New("reviewed public task quote requires the exact Sol projection")
	}
	return nil
}

// ReviewedRouteFiles are immutable inputs of the operator-started gateway.
// The authorizer measures them again before releasing each permit.
type ReviewedRouteFiles struct {
	Route         string `json:"route"`
	TLSPeerPolicy string `json:"tls_peer_policy"`
}

func (f ReviewedRouteFiles) matches(q ReviewedQuote) bool {
	return f.verify(q) == nil
}

var (
	errPricingRead = errors.New("reviewed pricing evidence could not be read")
	errPricingPath = errors.New("reviewed input requires a canonical path")
)

// PricingEvidenceUnavailable distinguishes absent or unreadable quote inputs
// from evidence that could be read and differs from the reviewed pin.
func PricingEvidenceUnavailable(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, errPricingRead)
}

func pricingReadError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return os.ErrNotExist
	case errors.Is(err, os.ErrPermission):
		return os.ErrPermission
	default:
		return errPricingRead
	}
}

func pricingPathError(err error) error {
	if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) ||
		errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENAMETOOLONG) {
		return errPricingPath
	}
	return pricingReadError(err)
}

func openPricingFile(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, pricingPathError(err)
	}
	if !privateFile(info) {
		return nil, errors.New("reviewed input requires a private regular owner file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, pricingPathError(err)
	}
	opened, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, pricingReadError(err)
	}
	if !privateFile(opened) || !os.SameFile(info, opened) {
		f.Close()
		return nil, errors.New("reviewed pricing input changed while opening")
	}
	return f, nil
}

func (f ReviewedRouteFiles) verify(q ReviewedQuote) error {
	var unavailable error
	for _, input := range []struct{ path, digest string }{{f.Route, q.HostRouteSHA256}, {f.TLSPeerPolicy, q.TLSPeerPolicySHA256}} {
		if err := verifySealedFile(input.path, input.digest); err != nil {
			if !PricingEvidenceUnavailable(err) {
				return err
			}
			unavailable = err
		}
	}
	return unavailable
}

func verifySealedFile(path, digest string) error {
	if err := verifySealedPath(path); err != nil {
		return err
	}
	f, err := openPricingFile(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := readSealedFile(f)
	if err != nil {
		return err
	}
	if contracts.SHA256(raw) != digest {
		return errors.New("reviewed input differs from the approved bytes")
	}
	return nil
}

func verifySealedPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errPricingPath
	}
	// Observe each component without following links so a dangling link
	// is reported as an invalid seal.
	separator := string(filepath.Separator)
	prefix := separator
	components := strings.Split(strings.TrimPrefix(path, separator), separator)
	for i, part := range components {
		prefix = filepath.Join(prefix, part)
		info, err := os.Lstat(prefix)
		if err != nil {
			return pricingPathError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errPricingPath
		}
		if i == len(components)-1 && !info.Mode().IsRegular() {
			return errors.New("reviewed input requires a regular file")
		}
	}
	return nil
}

func readSealedFile(f *os.File) ([]byte, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, pricingReadError(err)
	}
	if !privateFile(info) || info.Mode().Perm() != 0o400 || info.Size() < 1 || info.Size() > maxRequest {
		return nil, errors.New("reviewed input requires a sealed owner file with bounded contents")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxRequest+1))
	if err != nil {
		return nil, pricingReadError(err)
	}
	after, statErr := f.Stat()
	if statErr != nil {
		return nil, pricingReadError(statErr)
	}
	if len(raw) != int(info.Size()) || after.Size() != info.Size() ||
		after.Mode() != info.Mode() || !after.ModTime().Equal(info.ModTime()) {
		return nil, errors.New("reviewed input changed during measurement")
	}
	return raw, nil
}

// PublicTaskProjection binds the authorized launch to the exact text-only
// envelope the operator reviewed. It supplies no pricing authority.
type PublicTaskProjection struct {
	Binding       contracts.PublicTaskBinding `json:"binding"`
	RequestSHA256 string                      `json:"request_sha256"`
}

func ReviewPublicTask(input contracts.PublicTaskInput) (PublicTaskProjection, error) {
	projection, _, _, err := ReviewPublicTaskBodies(input)
	return projection, err
}

// ReviewedClampProjectionSHA256 identifies the fixed legacy text-only request.
func ReviewedClampProjectionSHA256() (string, error) {
	return textProjectionDigest(contracts.CodexSmokeModel, taskMessages(contracts.ReviewedClampPrompt))
}

// ReviewPublicTaskBodies exports the canonical generation and input-count
// bodies for the same reviewed public task. Neither body carries authority to
// send a request. The generation body's digest is the existing request pin.
func ReviewPublicTaskBodies(input contracts.PublicTaskInput) (PublicTaskProjection, []byte, []byte, error) {
	binding, err := input.Binding()
	if err != nil {
		return PublicTaskProjection{}, nil, nil, err
	}
	model := binding.EffectiveModel()
	messages := taskMessages(input.Prompt())
	generation, err := textProjectionBody(model, messages)
	if err != nil {
		return PublicTaskProjection{}, nil, nil, err
	}
	count, err := encodeProjection(textProjectionFields(model, messages))
	if err != nil {
		return PublicTaskProjection{}, nil, nil, err
	}
	return PublicTaskProjection{Binding: binding, RequestSHA256: contracts.SHA256(generation)}, generation, count, nil
}

func taskMessages(prompt string) []map[string]any {
	return []map[string]any{{"type": "message", "role": "user",
		"content": []map[string]string{{"type": "input_text", "text": prompt}}}}
}

func projectedRequestDigest(raw []byte) (string, error) {
	return projectedRequestDigestFor(raw, contracts.CodexSmokeModel, contracts.SHA256([]byte(contracts.ReviewedClampPrompt)), false)
}

func projectedRequestDigestFor(raw []byte, model, promptSHA256 string, publicTaskMessage bool) (string, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "", err
	}
	fields := []string{"model", "stream", "input", "tool_choice", "parallel_tool_calls", "reasoning", "store",
		"include", "prompt_cache_key", "text", "client_metadata"}
	if len(envelope) != len(fields) {
		return "", errors.New("unsupported Responses request envelope")
	}
	for _, key := range fields {
		if _, ok := envelope[key]; !ok {
			return "", errors.New("unsupported Responses request envelope")
		}
	}
	var items []map[string]json.RawMessage
	if string(envelope["stream"]) != "true" || json.Unmarshal(envelope["input"], &items) != nil || len(items) < 1 || len(items) > 8 {
		return "", errors.New("invalid text request input")
	}
	messages := make([]map[string]any, 0, len(items))
	inputTextBytes, declarations := 0, 0
	for _, item := range items {
		var kind, role string
		if len(item) != 4 || item["id"] == nil || json.Unmarshal(item["type"], &kind) != nil || json.Unmarshal(item["role"], &role) != nil {
			return "", errors.New("unknown native item")
		}
		if kind == "additional_tools" && role == "developer" {
			var tools []struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(item["tools"], &tools) != nil || len(tools) < 1 || len(tools) > 8 {
				return "", errors.New("invalid native tool declarations")
			}
			for _, tool := range tools {
				if tool.Type != "namespace" {
					return "", errors.New("unexpected native tool declaration")
				}
			}
			declarations++
			continue
		}
		var parts []map[string]json.RawMessage
		if kind != "message" || (role != "developer" && role != "user") || json.Unmarshal(item["content"], &parts) != nil || len(parts) < 1 || len(parts) > 4 {
			return "", errors.New("unsupported text-only input")
		}
		content := make([]map[string]string, 0, len(parts))
		for _, part := range parts {
			var text, partType string
			if len(part) != 2 || !bytes.HasPrefix(bytes.TrimSpace(part["text"]), []byte{'"'}) ||
				json.Unmarshal(part["text"], &text) != nil || strings.ContainsAny(text, "\u2028\u2029") ||
				json.Unmarshal(part["type"], &partType) != nil || partType != "input_text" {
				return "", errors.New("unsupported text-only part")
			}
			inputTextBytes += len(text)
			content = append(content, map[string]string{"type": partType, "text": text})
		}
		if role == "user" {
			matches := len(content) == 1 && contracts.SHA256([]byte(content[0]["text"])) == promptSHA256
			if publicTaskMessage && strings.HasPrefix(content[0]["text"], contracts.PublicTaskPromptPrefix) && !matches {
				return "", errors.New("public task contains an unapproved task message")
			}
			if matches {
				messages = append(messages, map[string]any{"type": kind, "role": role, "content": content})
			}
		}
	}
	if declarations != 1 || len(messages) != 1 || inputTextBytes < 1 || inputTextBytes > contracts.MaxReviewedGatewayInputTextBytes {
		return "", errors.New("reviewed text fixture input exceeds limits")
	}
	return textProjectionDigest(model, messages)
}

func textProjectionDigest(model string, messages []map[string]any) (string, error) {
	body, err := textProjectionBody(model, messages)
	if err != nil {
		return "", err
	}
	return contracts.SHA256(body), nil
}

func textProjectionBody(model string, messages []map[string]any) ([]byte, error) {
	body := textProjectionFields(model, messages)
	body["max_output_tokens"] = contracts.ReviewedOutputTokenLimit
	body["service_tier"] = "default"
	body["store"] = false
	body["stream"] = true
	return encodeProjection(body)
}

func textProjectionFields(model string, messages []map[string]any) map[string]any {
	return map[string]any{
		"input": messages, "model": model, "parallel_tool_calls": false,
		"tool_choice": "none", "tools": []string{},
	}
}

func encodeProjection(body map[string]any) ([]byte, error) {
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(body); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(output.Bytes(), []byte{'\n'}), nil
}
