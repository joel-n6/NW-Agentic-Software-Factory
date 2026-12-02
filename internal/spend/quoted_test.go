package spend

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReviewedQuoteUsesMaximumCacheRateAndCeilsWholeOutput(t *testing.T) {
	pin := contracts.SHA256([]byte("fixture"))
	q := ReviewedQuote{SchemaVersion: 1, HostRouteSHA256: pin, TLSPeerPolicySHA256: pin,
		ProjectedRequestSHA256: pin, PricingEvidenceSHA256: pin, Model: contracts.CodexSmokeModel,
		MaxInputTokens: 101, MaxOutputTokens: 512, Dispatches: 1, InputMicroUSDPerMillion: 400_000,
		CacheWriteMicroUSDPerMillion: 500_000, OutputMicroUSDPerMillion: 1_600_000,
		ExpiresAt: time.Now().UTC().Add(time.Minute)}
	amount, err := q.worstCase()
	if err != nil || amount != 870 {
		t.Fatalf("expected ceil(101 × 0.5 + 512 × 1.6) = 870 micro-USD, got %d (%v)", amount, err)
	}
	for _, edit := range []func(*ReviewedQuote){
		func(q *ReviewedQuote) { q.Dispatches = 2 }, func(q *ReviewedQuote) { q.MaxOutputTokens = 513 },
		func(q *ReviewedQuote) { q.MaxInputTokens = 1<<63 - 1 },
	} {
		changed := q
		edit(&changed)
		if _, err := changed.worstCase(); err == nil {
			t.Fatal("invalid price bound passed")
		}
	}
}

func TestReviewedTextProjectionIsClosedAndCanonical(t *testing.T) {
	prompt, _ := json.Marshal(contracts.ReviewedClampPrompt)
	user := `{"id":null,"type":"message","role":"user","content":[{"type":"input_text","text":` + string(prompt) + `}]}`
	body := `{"model":"gpt-6.2-sol","stream":true,"input":[{"id":null,"role":"developer","type":"additional_tools","tools":[{"type":"namespace"}]},` + user + `,{"id":null,"role":"developer","type":"message","content":[{"type":"input_text","text":"private generated context"}]}],"tool_choice":"auto","parallel_tool_calls":true,"reasoning":{},"store":false,"include":[],"prompt_cache_key":"volatile","text":{},"client_metadata":{}}`
	projected := `{"input":[{"content":[{"text":` + string(prompt) + `,"type":"input_text"}],"role":"user","type":"message"}],"max_output_tokens":512,"model":"gpt-6.2-sol","parallel_tool_calls":false,"service_tier":"default","store":false,"stream":true,"tool_choice":"none","tools":[]}`
	want := contracts.SHA256([]byte(projected))
	for _, candidate := range []string{body, strings.Replace(body, "volatile", "another", 1), strings.Replace(body, "private generated context", "new session text", 1)} {
		if got, err := projectedRequestDigest([]byte(candidate)); err != nil || got != want {
			t.Fatalf("projected request identity differs: %s (%v)", got, err)
		}
	}
	for _, candidate := range []string{
		strings.Replace(body, "Propose one change", "Propose several changes", 1),
		strings.Replace(body, user, user+","+user, 1),
		strings.Replace(body, string(prompt), `null`, 1),
		strings.Replace(body, "input_text", "input_image", 1),
		strings.Replace(body, `"client_metadata":{}`, `"client_metadata":{},"access_programs":[]`, 1),
	} {
		if _, err := projectedRequestDigest([]byte(candidate)); err == nil {
			t.Fatal("unsupported or ambiguous public task passed projection")
		}
	}
}
