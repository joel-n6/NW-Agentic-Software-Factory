package spend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

func TestPublicTaskProjectionRequiresExactLiveWorkerIntentAndKeylessTerms(t *testing.T) {
	for _, model := range []string{"", contracts.PublicTaskLunaModel} {
		t.Run("model-"+model, func(t *testing.T) { testPublicTaskProjection(t, model) })
	}
}

func testPublicTaskProjection(t *testing.T, model string) {
	t.Helper()
	root, pool := testPool(t, 3)
	g, key := testGrant(pool, 1, 1)
	g.Model = (contracts.PublicTaskInput{Model: model}).EffectiveModel()
	input := contracts.PublicTaskInput{Task: contracts.PublicFileTask{
		SchemaVersion: contracts.Version, File: "hours.py", Instructions: "Report whole hours rounded upward.",
		PreimageSHA256: contracts.SHA256([]byte("print(1)\n")), CheckSHA256: contracts.SHA256([]byte("check definition")),
	}, Preimage: "print(1)\n", Model: model}
	_, launch, enrollment := startAuthorizedPublicTask(t, g, input)
	projection, err := ReviewPublicTask(input)
	if err != nil {
		t.Fatal(err)
	}
	if old := contracts.SHA256([]byte(contracts.ReviewedClampPrompt)); old == projection.Binding.PromptSHA256 {
		t.Fatal("public task reused the clamp prompt")
	}
	enrollment.PublicTask = &projection
	withQuote := enrollment
	withQuote.Quote, withQuote.ReviewedFiles = &ReviewedQuote{}, &ReviewedRouteFiles{}
	if withQuote.validate() == nil {
		t.Fatal("synthetic public task enabled a priced route")
	}

	makeHandler := func(enrollment PendingEnrollment) *PendingAuthorizer {
		t.Helper()
		h, err := NewPendingAuthorizer(t.Context(), root, enrollment, launch.ProfileSHA256, ReviewWindow)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	bodyFor := func(text string) string { return publicTaskEnvelope(t, g.Model, text) }
	h := makeHandler(enrollment)
	if status := check(h, request(t.Context(), key, bodyFor(input.Prompt()+" Foreign edit."))); status != http.StatusForbidden {
		t.Fatalf("different native user message got %d", status)
	}
	exact := bodyFor(input.Prompt())
	extra := strings.Replace(exact, `],"tool_choice"`,
		`,{"id":null,"type":"message","role":"user","content":[{"type":"input_text","text":"Propose one change to the public file stranger.py."}]}],"tool_choice"`, 1)
	if extra == exact || check(h, request(t.Context(), key, extra)) != http.StatusForbidden {
		t.Fatal("a second Propose one change to the public file stranger.py. passed the synthetic projection guard")
	}

	foreign := enrollment
	otherProjection := projection
	otherProjection.Binding.TaskSHA256 = strings.Repeat("a", 64)
	foreign.PublicTask = &otherProjection
	if status := check(makeHandler(foreign), request(t.Context(), key, exact)); status != http.StatusConflict {
		t.Fatalf("different approved task got %d", status)
	}
	wrongModel := enrollment
	wrongModel.Terms.Model = contracts.PublicTaskLunaModel
	if model == contracts.PublicTaskLunaModel {
		wrongModel.Terms.Model = contracts.CodexSmokeModel
	}
	if wrongModel.validate() == nil {
		t.Fatal("different spend model passed enrollment")
	}
	if status := check(h, request(t.Context(), key, strings.Replace(exact, g.Model, wrongModel.Terms.Model, 1))); status != http.StatusForbidden {
		t.Fatalf("different gateway model got %d", status)
	}
	legacy := enrollment
	legacy.PublicTask = nil
	if status := check(makeHandler(legacy), request(t.Context(), key, exact)); status != http.StatusConflict {
		t.Fatalf("legacy permit on a public task got %d", status)
	}
	if state := readLedger(t, root); len(state.Pending) != 0 || len(state.Reservations) != 0 {
		t.Fatal("mismatched approval reserved spend")
	}
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(response, request(t.Context(), key, exact))
		close(done)
	}()
	review, _ := currentPending(t, h.ReviewHandler())
	if status := approve(t, h.ReviewHandler(), review); status != http.StatusNoContent {
		t.Fatalf("exact approval got %d", status)
	}
	<-done
	if response.Code != http.StatusNoContent {
		t.Fatalf("exact dispatch got %d", response.Code)
	}
	if status := check(makeHandler(enrollment), request(t.Context(), key, exact)); status != http.StatusConflict {
		t.Fatalf("replayed approval got %d", status)
	}
	state := readLedger(t, root)
	if len(state.Pending) != 1 || len(state.Reservations) != 1 {
		t.Fatal("exact synthetic dispatch did not reserve exactly once")
	}
}

func startAuthorizedPublicTask(t *testing.T, g Grant, input contracts.PublicTaskInput) (worker.Service, contracts.LaunchRequest, PendingEnrollment) {
	t.Helper()
	svc, launch, enrollment := pendingWorker(t, g, pendingRunner{})
	launch.Kind = contracts.KindPublicTaskCodex
	launch.ProfileSHA256 = lima.PublicTaskNativeProfileFor(input.Model)
	if input.FundedPublicTask {
		launch.ProfileSHA256 = lima.FundedPublicTaskNativeProfileSHA256()
	}
	launch.PublicTask = &input
	in, err := launch.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	enrollment.Worker.RequestSHA256 = in.RequestDigest
	svc.Authorize = func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
		approved := launch.PolicySHA256
		return &contracts.LaunchAuthorization{SchemaVersion: contracts.Version, Allowed: true, RequestSHA256: in.RequestDigest,
			PolicySHA256: approved, GrantSHA256: approved, FactsSHA256: approved, DecisionSHA256: approved}, nil
	}
	if _, err := svc.Start(t.Context(), launch); err != nil {
		t.Fatal(err)
	}
	return svc, launch, enrollment
}

func publicTaskEnvelope(t *testing.T, model, text string) string {
	t.Helper()
	prompt, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	return `{"model":"` + model + `","stream":true,"input":[{"id":null,"role":"developer","type":"additional_tools",` +
		`"tools":[{"type":"namespace"}]},{"id":null,"type":"message","role":"user","content":[{"type":"input_text","text":` +
		string(prompt) + `}]}],"tool_choice":"auto","parallel_tool_calls":true,"reasoning":{},"store":false,"include":[],"prompt_cache_key":"volatile","text":{},"client_metadata":{}}`
}
