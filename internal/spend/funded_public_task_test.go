package spend

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func fundedTaskFixture(t *testing.T, file string) (string, string, contracts.PublicTaskInput, PendingEnrollment) {
	t.Helper()
	// Fixture tariffs yield a four-micro-dollar pool, distinct from the live ledger.
	dir, pool := testPool(t, 4)
	g, key := testGrant(pool, 1, 4)
	g.Model = contracts.PublicTaskLunaModel
	g.Launch.StepID, g.Launch.AttemptID, g.Launch.LaunchID = "builder", "one", "public-file"
	preimage := "print(17)\n"
	input := contracts.PublicTaskInput{Task: contracts.PublicFileTask{
		SchemaVersion: contracts.Version, File: file, Instructions: "Correct the output in the disposable source.",
		PreimageSHA256: contracts.SHA256([]byte(preimage)), CheckSHA256: contracts.SHA256([]byte(file + " tests")),
	}, Preimage: preimage, Model: g.Model, FundedPublicTask: true}
	_, _, e := startAuthorizedPublicTask(t, g, input)
	enrollPublicTaskQuote(t, &e, input)
	e.FundedPublicTask = &FundedPublicTask{Projection: *e.PublicTask, PriceBasis: FundedPublicTaskPriceBasis{
		SchemaVersion: version, Model: g.Model, ServiceTier: "default", Region: "global-or-regional-upper",
		ContextBand: "full-context", MaxInputTokens: fundedLunaFullContext, InputMicroUSDPerMillion: 2,
		CacheWriteMicroUSDPerMillion: 3, OutputMicroUSDPerMillion: 4,
		SourceEvidenceSHA256: contracts.SHA256([]byte("fixture tariff")), ExpiresAt: g.ExpiresAt.Add(time.Minute),
	}}
	e.PublicTask, e.PreviewOnly = nil, false
	e.Quote.Model, e.Quote.MaxInputTokens = g.Model, fundedLunaFullContext
	e.Quote.InputMicroUSDPerMillion, e.Quote.CacheWriteMicroUSDPerMillion, e.Quote.OutputMicroUSDPerMillion = 2, 3, 4
	resealFundedQuote(t, &e)
	return dir, key, input, e
}

func resealFundedQuote(t *testing.T, e *PendingEnrollment) {
	t.Helper()
	var err error
	e.Quote.PricingEvidenceSHA256, err = contracts.Digest(e.FundedPublicTask.PriceBasis)
	if err != nil {
		t.Fatal(err)
	}
	e.Terms.PricingBasisSHA256, err = contracts.Digest(*e.Quote)
	if err != nil {
		t.Fatal(err)
	}
	e.Terms.WorstCaseMicroUSD, err = e.Quote.worstCaseFor(contracts.PublicTaskLunaModel)
	if err != nil {
		t.Fatal(err)
	}
}

func fundedAuthority(t *testing.T, dir string, e PendingEnrollment) FundingAuthority {
	t.Helper()
	parent, pool := testPool(t, 20)
	releaseSHA := contracts.SHA256([]byte("independently pinned fixture release"))
	enrollmentSHA := contracts.SHA256([]byte("independently pinned fixture enrollment bytes"))
	receipt, err := FundTask(t.Context(), parent, pool, dir, e, releaseSHA, enrollmentSHA)
	if err != nil {
		t.Fatal(err)
	}
	return FundingAuthority{State: parent, Pool: pool, Receipt: receipt}
}

func TestFundedPublicTaskRequiresIndependentQuoteAndMode(t *testing.T) {
	t.Parallel()
	dir, _, _, e := fundedTaskFixture(t, "tools/units.py")
	if err := CheckFundedActivation(t.Context(), dir, e); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*PendingEnrollment)
	}{
		{"preview", func(f *PendingEnrollment) { f.PreviewOnly = true }},
		{"synthetic public mode", func(f *PendingEnrollment) {
			f.PublicTask = &f.FundedPublicTask.Projection
		}},
		{"flag downgraded", func(f *PendingEnrollment) {
			f.PublicTask = &f.FundedPublicTask.Projection
			f.FundedPublicTask, f.Quote, f.ReviewedFiles = nil, nil, nil
		}},
		{"clamp mode with Luna quote", func(f *PendingEnrollment) { f.FundedPublicTask = nil }},
		{"unfunded public binding in funded quote", func(f *PendingEnrollment) {
			f.FundedPublicTask.Projection.Binding.FundedPublicTask = false
		}},
		{"substituted projection", func(f *PendingEnrollment) {
			f.FundedPublicTask.Projection.RequestSHA256 = contracts.SHA256([]byte("different body"))
		}},
		{"wrong scheduled launch", func(f *PendingEnrollment) { f.Terms.Launch.AttemptID = "two" }},
		{"pool sized for multiple requests", func(f *PendingEnrollment) { f.Terms.Pool.LimitMicroUSD++ }},
		{"changed quote deadline", func(f *PendingEnrollment) {
			f.Quote.ExpiresAt = f.Terms.ExpiresAt.Add(time.Second)
			resealFundedQuote(t, f)
		}},
		{"expired independent tariff", func(f *PendingEnrollment) {
			f.FundedPublicTask.PriceBasis.ExpiresAt = f.Terms.ExpiresAt.Add(-time.Second)
			resealFundedQuote(t, f)
		}},
		{"shortened input bound", func(f *PendingEnrollment) {
			f.FundedPublicTask.PriceBasis.MaxInputTokens--
			f.Quote.MaxInputTokens--
			resealFundedQuote(t, f)
		}},
		{"changed tier", func(f *PendingEnrollment) {
			f.FundedPublicTask.PriceBasis.ServiceTier = "auto"
			resealFundedQuote(t, f)
		}},
		{"changed tariff rates", func(f *PendingEnrollment) {
			f.Quote.OutputMicroUSDPerMillion++
			resealFundedQuote(t, f)
		}},
		{"changed journal identity", func(f *PendingEnrollment) {
			f.Worker.JournalSHA256 = contracts.SHA256([]byte("different journal"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed, funded, quote := e, *e.FundedPublicTask, *e.Quote
			changed.FundedPublicTask, changed.Quote = &funded, &quote
			tc.change(&changed)
			if err := CheckFundedActivation(t.Context(), dir, changed); err == nil {
				t.Fatal("invalid funded task can activate")
			}
			if tc.name == "flag downgraded" || tc.name == "clamp mode with Luna quote" {
				if err := changed.validate(); err == nil {
					t.Fatal("funded task passed through earlier enrollment mode")
				}
			}
		})
	}
	alreadyExpired, funded, quote := e, *e.FundedPublicTask, *e.Quote
	alreadyExpired.FundedPublicTask, alreadyExpired.Quote = &funded, &quote
	alreadyExpired.Terms.NotBefore = time.Now().UTC().Add(-time.Minute)
	alreadyExpired.Terms.ExpiresAt = time.Now().UTC().Add(-time.Second)
	alreadyExpired.Quote.ExpiresAt = alreadyExpired.Terms.ExpiresAt
	resealFundedQuote(t, &alreadyExpired)
	if err := CheckFundedActivation(t.Context(), dir, alreadyExpired); err == nil {
		t.Fatal("expired quote activated")
	}
}

func TestFundedPublicTaskPermitsOnlyExactWorkerAndOneReservation(t *testing.T) {
	for _, file := range []string{"tools/units.py", "tests/test_retry.py"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			dir, key, input, e := fundedTaskFixture(t, file)
			profile := lima.FundedPublicTaskNativeProfileSHA256()
			parent := fundedAuthority(t, dir, e)
			if _, err := NewPendingAuthorizer(t.Context(), dir, e, profile, ReviewWindow); err == nil {
				t.Fatal("generic constructor accepted paid mode without funding authority")
			}
			makeHandler := func(profile string) *PendingAuthorizer {
				t.Helper()
				h, err := NewFundedPendingAuthorizer(t.Context(), dir, e, profile, ReviewWindow, parent)
				if err != nil {
					t.Fatal(err)
				}
				return h
			}
			exact := publicTaskEnvelope(t, e.Terms.Model, input.Prompt())
			handler := makeHandler(profile)
			foreignBody := publicTaskEnvelope(t, e.Terms.Model, input.Prompt()+" altered")
			if got := check(handler, request(t.Context(), key, foreignBody)); got != http.StatusForbidden {
				t.Fatalf("foreign request returned %d", got)
			}
			foreign, projection := e, *e.FundedPublicTask
			projection.Projection.Binding.TaskSHA256 = contracts.SHA256([]byte("different approved task"))
			foreign.FundedPublicTask = &projection
			if _, err := NewFundedPendingAuthorizer(t.Context(), dir, foreign, profile, ReviewWindow, parent); err == nil {
				t.Fatal("different approved task reused parent allocation")
			}
			foreign = e
			foreign.Worker.RequestSHA256 = contracts.SHA256([]byte("different exact worker request"))
			if _, err := NewFundedPendingAuthorizer(t.Context(), dir, foreign, profile, ReviewWindow, parent); err == nil {
				t.Fatal("different durable worker request reused parent allocation")
			}
			if got := check(makeHandler(lima.PublicTaskNativeProfileFor(contracts.PublicTaskLunaModel)),
				request(t.Context(), key, exact)); got != http.StatusConflict {
				t.Fatalf("different prepared worker profile returned %d", got)
			}
			if state := readLedger(t, dir); len(state.Pending) != 0 || len(state.Reservations) != 0 {
				t.Fatal("refused callback changed spend state")
			}
			response := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				handler.ServeHTTP(response, request(t.Context(), key, exact))
			}()
			review, _ := currentPending(t, handler.ReviewHandler())
			// A durable pending-review fence consumes eligibility before approval.
			if err := CheckFundedActivation(t.Context(), dir, e); err == nil {
				t.Fatal("pending review allowed a second activation")
			}
			if got := approve(t, handler.ReviewHandler(), review); got != http.StatusNoContent {
				t.Fatalf("owner approval returned %d", got)
			}
			<-done
			if response.Code != http.StatusNoContent {
				t.Fatalf("exact callback returned %d", response.Code)
			}
			if got := check(handler, request(t.Context(), key, exact)); got != http.StatusConflict {
				t.Fatalf("replay returned %d", got)
			}
			state := readLedger(t, dir)
			if len(state.Pending) != 1 || len(state.Reservations) != 1 || state.Reservations[0].AmountMicroUSD != 4 {
				t.Fatal("exact callback did not reserve the whole funded child pool exactly once")
			}
			if got, err := ReservedDispatch(t.Context(), dir, e); err != nil || got != review.CallbackID {
				t.Fatalf("reserved dispatch %q, %v", got, err)
			}
			if _, err := NewFundedPendingAuthorizer(t.Context(), dir, e, profile, ReviewWindow, parent); err == nil {
				t.Fatal("restarted authorizer admitted a consumed child pool")
			}
		})
	}
}

func TestFundedPublicTaskParentFenceSurvivesChildLedgerRestore(t *testing.T) {
	t.Parallel()
	dir, key, input, e := fundedTaskFixture(t, "tools/replay.py")
	parent := fundedAuthority(t, dir, e)
	profile := lima.FundedPublicTaskNativeProfileSHA256()
	ledgerPath := filepath.Join(dir, ledgerName)
	previous, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	clone := t.TempDir()
	for _, name := range []string{ledgerName, lockName} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(clone, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewFundedPendingAuthorizer(t.Context(), clone, e, profile, ReviewWindow, parent); err == nil {
		t.Fatal("independent child directory reused the parent allocation")
	}

	first, err := NewFundedPendingAuthorizer(t.Context(), dir, e, profile, ReviewWindow, parent)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewFundedPendingAuthorizer(t.Context(), dir, e, profile, ReviewWindow, parent)
	if err != nil {
		t.Fatal(err)
	}
	body := publicTaskEnvelope(t, e.Terms.Model, input.Prompt())
	moved := filepath.Join(t.TempDir(), "original-child")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(clone, dir); err != nil {
		t.Fatal(err)
	}
	if got := check(first, request(t.Context(), key, body)); got == http.StatusNoContent ||
		len(readLedger(t, dir).Pending) != 0 {
		t.Fatalf("substituted child directory after startup was accepted: %d", got)
	}
	if err := os.Rename(dir, clone); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	dispatch := func(handler *PendingAuthorizer, parallel *PendingAuthorizer) int {
		t.Helper()
		res := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			handler.ServeHTTP(res, request(t.Context(), key, body))
		}()
		review, _ := currentPending(t, handler.ReviewHandler())
		if parallel != nil {
			if got := check(parallel, request(t.Context(), key, body)); got != http.StatusConflict {
				t.Fatalf("concurrent authorizer returned %d", got)
			}
		}
		if got := approve(t, handler.ReviewHandler(), review); got != http.StatusNoContent {
			t.Fatalf("review approval returned %d", got)
		}
		<-done
		return res.Code
	}
	if got := dispatch(first, second); got != http.StatusNoContent {
		t.Fatalf("initial dispatch returned %d", got)
	}
	// Simulate an accidental restoration of the old child ledger in the same
	// directory. Its directory identity and original pool ID still match.
	if err := os.WriteFile(ledgerPath, previous, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := dispatch(second, nil); got == http.StatusNoContent {
		t.Fatal("a restored child permitted a second dispatch")
	}
	if state := readLedger(t, dir); len(state.Reservations) != 0 {
		t.Fatal("second dispatch reserved restored child funds")
	}
	if state := readLedger(t, parent.State); len(state.Reservations) != 1 || state.Reservations[0].AmountMicroUSD != 4 {
		t.Fatal("parent funding changed after refusing a restored child")
	}
}
