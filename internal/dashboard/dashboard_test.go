package dashboard

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/subscription"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestBrowserSessionAuthorization(t *testing.T) {
	const host = "127.0.0.1:8123"
	router := handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", nil, true, "", nil, EvidenceSource{}, PreviewSource{})
	for _, check := range []struct {
		name, method, host, path, token string
		status                          int
	}{
		{"shell", "GET", host, "/", "", http.StatusOK},
		{"wrong host", "GET", "example.invalid", "/api/work", "fixture-session", http.StatusMisdirectedRequest},
		{"missing token", "GET", host, "/api/work", "", http.StatusUnauthorized},
		{"no token for providers", "GET", host, "/api/providers", "", http.StatusUnauthorized},
		{"no token for release reviews", "GET", host, "/api/releases/reviews", "", http.StatusUnauthorized},
		{"no token for release build", "GET", host, "/api/releases/build", "", http.StatusUnauthorized},
		{"release build cannot dispatch", "POST", host, "/api/releases/build", "fixture-session", http.StatusMethodNotAllowed},
		{"no token for publication", "GET", host, "/api/releases/publication", "", http.StatusUnauthorized},
		{"publication status cannot write", "POST", host, "/api/releases/publication", "fixture-session", http.StatusMethodNotAllowed},
		{"no token for merge protection", "GET", host, "/api/releases/merge-protection", "", http.StatusUnauthorized},
		{"merge protection cannot write", "POST", host, "/api/releases/merge-protection", "fixture-session", http.StatusMethodNotAllowed},
		{"merge protection requires saved scope", "GET", host, "/api/releases/merge-protection", "fixture-session", http.StatusBadRequest},
		{"wrong token", "GET", host, "/api/work", "wrong", http.StatusUnauthorized},
		{"token in query", "GET", host, "/api/work?token=fixture-session", "", http.StatusUnauthorized},
		{"mutation", "POST", host, "/api/work", "fixture-session", http.StatusMethodNotAllowed},
		{"no file browsing", "GET", host, "/api/../AGENTS.md", "fixture-session", http.StatusNotFound},
		{"demo", "GET", host, "/api/work", "fixture-session", http.StatusOK},
	} {
		t.Run(check.name, func(t *testing.T) {
			request := httptest.NewRequest(check.method, "http://"+check.host+check.path, nil)
			if check.token != "" {
				request.Header.Set("Authorization", "Bearer "+check.token)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != check.status || response.Header().Get("Cache-Control") != "no-store" ||
				response.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("response %d %v", response.Code, response.Header())
			}
			if check.name == "demo" {
				var report snapshot
				if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil || report.Mode != "demo" ||
					len(report.Sources) != 3 || len(report.Sources[0].Runs) == 0 {
					t.Fatalf("missing labeled demo fixture: %v", err)
				}
			}
		})
	}
}

func TestInboxEnrollmentAcrossSocketsAndRestarts(t *testing.T) {
	scope := *demoSnapshot(time.Now()).Sources[0].Scope
	read := func(id int, epoch string) source {
		return readSource(t.Context(), id, "disposable", func(context.Context, string, string) (contracts.OperatorWorkPage, error) {
			return contracts.OperatorWorkPage{SchemaVersion: contracts.Version, Scope: scope, EpochID: epoch, Items: []contracts.OperatorWork{}}, nil
		}, historyCursor{})
	}
	first := read(1, "original-epoch")
	if first.EnrollmentID == "" || first.EnrollmentID != read(2, "original-epoch").EnrollmentID ||
		first.EnrollmentID == read(1, "next-epoch").EnrollmentID {
		t.Fatal("inbox identity must follow the enrollment across socket changes")
	}
	body, err := json.Marshal(first)
	if err != nil || bytes.Contains(body, []byte("original-epoch")) {
		t.Fatal("raw epoch escaped the operator view")
	}
}

func TestReadSourceReportsUnavailableAndDoesNotMixEnrollments(t *testing.T) {
	unavailable := readSource(t.Context(), 1, "disposable", func(context.Context, string, string) (contracts.OperatorWorkPage, error) {
		return contracts.OperatorWorkPage{}, errors.New("private path")
	}, historyCursor{})
	if unavailable.Scope != nil || unavailable.Error == "" || unavailable.Error == "private path" {
		t.Fatalf("unverified source or raw error escaped: %+v", unavailable)
	}

	fixture := demoSnapshot(time.Now().UTC().Truncate(time.Second))
	scope := fixture.Sources[0].Scope
	runs := fixture.Sources[0].Runs
	for len(runs) < contracts.OperatorPageSize {
		work := runs[len(runs)-1]
		work.SubmissionID += "a"
		runs = append(runs, work)
	}
	result := readSource(t.Context(), 1, "disposable", func(_ context.Context, _ string, after string) (contracts.OperatorWorkPage, error) {
		if after != "" {
			return contracts.OperatorWorkPage{SchemaVersion: contracts.Version, Scope: *scope, EpochID: "new-epoch", Items: []contracts.OperatorWork{}}, nil
		}
		return contracts.OperatorWorkPage{SchemaVersion: contracts.Version, Scope: *scope, EpochID: "old-epoch", Items: runs,
			NextAfter: runs[len(runs)-1].SubmissionID}, nil
	}, historyCursor{})
	if result.Scope != nil || len(result.Runs) != 0 || result.Error != "The enrollment changed during refresh. Try again." {
		t.Fatalf("a refresh mixed unverified work: %+v", result)
	}
}

func TestWorkHistoryContinuationRemainsBoundToItsEnrollment(t *testing.T) {
	const host = "127.0.0.1:8123"
	sample := demoSnapshot(time.Now().UTC().Truncate(time.Second))
	var repos = map[string]int{"first.sock": 0, "second.sock": 1}
	template := sample.Sources[0].Runs[0]
	runs := make([]contracts.OperatorWork, maxPages*contracts.OperatorPageSize+3)
	for i := range runs {
		runs[i] = template
		runs[i].SubmissionID = fmt.Sprintf("submission-%03d", i+1)
	}
	epoch := "original-epoch"
	list := func(_ context.Context, socket, after string) (contracts.OperatorWorkPage, error) {
		page := contracts.OperatorWorkPage{SchemaVersion: contracts.Version, Scope: *sample.Sources[repos[socket]].Scope,
			EpochID: epoch, Items: []contracts.OperatorWork{}}
		for _, item := range runs {
			if item.SubmissionID <= after {
				continue
			}
			if len(page.Items) == contracts.OperatorPageSize {
				page.NextAfter = page.Items[len(page.Items)-1].SubmissionID
				break
			}
			page.Items = append(page.Items, item)
		}
		return page, nil
	}
	router := handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", []string{"first.sock", "second.sock"}, false, "", list, EvidenceSource{}, PreviewSource{})
	get := func(query string, authenticated bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/work"+query, nil)
		if authenticated {
			request.Header.Set("Authorization", "Bearer fixture-session")
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("wanted %d, received %d: %s", want, response.Code, response.Body)
		}
		return response
	}
	var initial snapshot
	if err := json.Unmarshal(get("", true, http.StatusOK).Body.Bytes(), &initial); err != nil || len(initial.Sources) != 2 {
		t.Fatalf("invalid initial work list: %v", err)
	}
	first := initial.Sources[0]
	if first.Continuation == nil || len(first.Runs) != len(runs)-3 || first.Continuation.After != first.Runs[len(first.Runs)-1].SubmissionID {
		t.Fatal("initial source lost its exact continuation")
	}
	query := url.Values{"source": {"1"}, "after": {first.Continuation.After}, "enrollment": {first.Continuation.Enrollment}}
	get("?"+query.Encode(), false, http.StatusUnauthorized)
	var rest source
	if err := json.Unmarshal(get("?"+query.Encode(), true, http.StatusOK).Body.Bytes(), &rest); err != nil ||
		rest.Scope == nil || *rest.Scope != *first.Scope || rest.Continuation != nil || len(rest.Runs) != 3 ||
		rest.Runs[0].SubmissionID != runs[len(runs)-3].SubmissionID || rest.Runs[2].SubmissionID != runs[len(runs)-1].SubmissionID {
		t.Fatalf("missing or misordered continuation: %+v, %v", rest, err)
	}
	query.Set("source", "2")
	get("?"+query.Encode(), true, http.StatusConflict)
	query.Set("source", "1")
	epoch = "changed-epoch"
	get("?"+query.Encode(), true, http.StatusConflict)
	query.Set("after", "../private")
	get("?"+query.Encode(), true, http.StatusBadRequest)
}

func TestProviderReadbackUsesOwnerSettings(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := providerconfig.Empty()
	config.Connections = []providerconfig.Connection{{ID: "fixture", RouteID: providerconfig.SyntheticRoute, Enabled: true}}
	saved, err := providerconfig.Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8123"
	router := handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", nil, false, dir, nil, EvidenceSource{}, PreviewSource{})
	request := httptest.NewRequest("GET", "http://"+host+"/api/providers", nil)
	request.Header.Set("Authorization", "Bearer fixture-session")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	var view struct {
		Configured bool
		Settings   providerconfig.Snapshot
	}
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || response.Code != http.StatusOK ||
		!view.Configured || view.Settings.Revision != saved.Revision || len(view.Settings.Config.Connections) != 1 ||
		view.Settings.Config.Connections[0] != config.Connections[0] {
		t.Fatalf("console did not read the saved owner settings: %v", err)
	}
}

func TestConnectOpenAIRejectsCredentialsAndCrossOriginRequests(t *testing.T) {
	const host = "127.0.0.1:8123"
	const syntheticKey = "sk-fixture-key-must-stay-out-of-the-browser"
	for _, endpoint := range []string{"/api/providers/connect-openai", "/api/providers/replace-openai", "/api/providers/remove-openai"} {
		for _, test := range []struct {
			method, token, origin, query, body string
			want                               int
		}{
			{http.MethodGet, "session", "", "", "", http.StatusNotFound},
			{http.MethodPost, "", "http://" + host, "", "", http.StatusUnauthorized},
			{http.MethodPost, "session", "http://example.invalid", "", "", http.StatusForbidden},
			{http.MethodPost, "session", "http://" + host, "?key=" + syntheticKey, "", http.StatusBadRequest},
			{http.MethodPost, "session", "http://" + host, "", syntheticKey, http.StatusBadRequest},
		} {
			router := handler(newSubscriptionPrompts(t.Context()), host, "session", nil, false, t.TempDir(), nil, EvidenceSource{}, PreviewSource{})
			request := httptest.NewRequest(test.method, "http://"+host+endpoint+test.query, strings.NewReader(test.body))
			request.Header.Set("Origin", test.origin)
			request.Header.Set("Authorization", "Bearer "+test.token)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != test.want || response.Header().Get("Cache-Control") != "no-store" ||
				strings.Contains(response.Body.String(), syntheticKey) {
				t.Fatalf("unexpected prompt response: %s %s status %d, wanted %d", test.method, endpoint, response.Code, test.want)
			}
		}
	}
}

func TestRemoveOpenAIReportsOnlyRemovalOutcomes(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + "/api/providers/remove-openai"
	remove := openAIPrompts["/api/providers/remove-openai"]
	for _, row := range []struct{ event, want string }{
		{"removed", "removed"},
		{"unconfirmed", "unconfirmed"},
		{"canceled", "canceled"},
		// A removal never reports a key as ready.
		{"ready", "failed"},
	} {
		var connection nativeConnection
		events := make(chan string, 1)
		open := func(context.Context) (<-chan string, error) { return events, nil }
		start := httptest.NewRequest(http.MethodPost, endpoint, nil)
		start.Header.Set("Origin", "http://"+host)
		response := httptest.NewRecorder()
		connection.serveOpenAI(response, start, host, t.TempDir(), open, remove.reportable...)
		attempt := response.Header().Get("X-Factory-Connect-Attempt")
		if response.Code != http.StatusAccepted || attempt == "" {
			t.Fatalf("removal prompt was not acknowledged: status %d", response.Code)
		}
		events <- row.event
		want := "{\"state\":\"" + row.want + "\"}\n"
		reported := false
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline) && !reported; time.Sleep(time.Millisecond) {
			request := httptest.NewRequest(http.MethodGet, endpoint, nil)
			request.Header.Set("X-Factory-Connect-Attempt", attempt)
			read := httptest.NewRecorder()
			connection.serveOpenAI(read, request, host, ".", open, remove.reportable...)
			reported = read.Code == http.StatusOK && read.Body.String() == want
		}
		if !reported {
			t.Fatalf("removal outcome %s did not report %s", row.event, row.want)
		}
	}
}

func TestConnectOpenAIReportsOnlyTheMatchingAttempt(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + "/api/providers/connect-openai"
	var connection nativeConnection
	events := make(chan string, 1)
	open := func(context.Context) (<-chan string, error) { return events, nil }
	start := httptest.NewRequest(http.MethodPost, endpoint, nil)
	start.Header.Set("Origin", "http://"+host)
	response := httptest.NewRecorder()
	connection.serveOpenAI(response, start, host, t.TempDir(), open)
	attempt := response.Header().Get("X-Factory-Connect-Attempt")
	if response.Code != http.StatusAccepted || attempt == "" || response.Body.Len() != 0 {
		t.Fatalf("native attempt was not acknowledged: status %d", response.Code)
	}
	read := func(id string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, endpoint, nil)
		request.Header.Set("X-Factory-Connect-Attempt", id)
		response := httptest.NewRecorder()
		connection.serveOpenAI(response, request, host, ".", open)
		return response
	}
	if response := read("999"); response.Code != http.StatusNotFound {
		t.Fatalf("foreign attempt should be unavailable: status %d", response.Code)
	}
	if response := read(attempt); response.Code != http.StatusOK || response.Body.String() != "{\"state\":\"pending\"}\n" {
		t.Fatalf("new attempt did not report pending: status %d", response.Code)
	}
	events <- "canceled"
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if response := read(attempt); response.Code == http.StatusOK && response.Body.String() == "{\"state\":\"canceled\"}\n" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("native cancellation did not reach the console")
}

func TestSubscriptionSignInRejectsCredentialsParametersAndCrossOriginRequests(t *testing.T) {
	const host = "127.0.0.1:8123"
	const syntheticToken = "fixture-token-must-stay-out-of-the-browser"
	for _, test := range []struct {
		method, path, token, origin, query, body string
		settings                                 bool
		want                                     int
	}{
		// The latest attempt is readable with the session, for a reloaded page.
		{http.MethodGet, signInPath + "claude", "session", "", "", "", true, http.StatusOK},
		{http.MethodGet, signInPath + "claude", "", "", "", "", true, http.StatusUnauthorized},
		{http.MethodGet, signInPath + "claude", "session", "", "?attempt=1", "", true, http.StatusBadRequest},
		{http.MethodPost, signInPath + "claude", "", "http://" + host, "", "", true, http.StatusUnauthorized},
		{http.MethodPost, signInPath + "codex", "session", "http://example.invalid", "", "", true, http.StatusForbidden},
		{http.MethodPost, signInPath + "codex", "session", "http://" + host, "", "", false, http.StatusForbidden},
		{http.MethodPost, signInPath + "gemini", "session", "http://" + host, "?token=" + syntheticToken, "", true, http.StatusBadRequest},
		{http.MethodPost, signInPath + "claude", "session", "http://" + host, "", syntheticToken, true, http.StatusBadRequest},
		{http.MethodPost, signInPath + "unknown", "session", "http://" + host, "", "", true, http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/providers/subscriptions", "", "", "", "", true, http.StatusUnauthorized},
		{http.MethodGet, "/api/providers/subscriptions", "session", "", "", "", false, http.StatusForbidden},
		{http.MethodGet, "/api/providers/subscriptions", "session", "", "?id=" + syntheticToken, "", true, http.StatusBadRequest},
	} {
		settings := ""
		if test.settings {
			settings = t.TempDir()
		}
		router := handler(newSubscriptionPrompts(t.Context()), host, "session", nil, false, settings, nil, EvidenceSource{}, PreviewSource{})
		request := httptest.NewRequest(test.method, "http://"+host+test.path+test.query, strings.NewReader(test.body))
		request.Header.Set("Origin", test.origin)
		request.Header.Set("Authorization", "Bearer "+test.token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != test.want || response.Header().Get("Cache-Control") != "no-store" ||
			strings.Contains(response.Body.String(), syntheticToken) {
			t.Fatalf("unexpected sign-in response: %s %s status %d, wanted %d", test.method, test.path, response.Code, test.want)
		}
	}
}

func TestSubscriptionSignInReportsVendorOutcomeToTheMatchingAttempt(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + signInPath + "claude"
	var connection nativeConnection
	events := make(chan string, 1)
	opened := 0
	open := func(context.Context, *subscription.Reservation, string) (<-chan string, error) {
		if opened++; opened > 1 {
			return nil, subscription.ErrBusy
		}
		return events, nil
	}
	start := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, endpoint, nil)
		request.Header.Set("Origin", "http://"+host)
		response := httptest.NewRecorder()
		connection.serveSignIn(response, request, host, t.TempDir(), nil, noReservation, open)
		return response
	}
	response := start()
	attempt := response.Header().Get("X-Factory-Connect-Attempt")
	if response.Code != http.StatusAccepted || attempt == "" || response.Body.Len() != 0 {
		t.Fatalf("sign-in attempt was not acknowledged: status %d", response.Code)
	}
	if response := start(); response.Code != http.StatusConflict || response.Header().Get("X-Factory-Latest-Attempt") != attempt ||
		response.Header().Get("X-Factory-Refused-By-Attempt") != attempt {
		// The refusal names the attempt current when it was refused, and
		// says that attempt caused it.
		t.Fatalf("second sign-in should be refused by attempt %s: status %d, latest %q, refused by %q",
			attempt, response.Code, response.Header().Get("X-Factory-Latest-Attempt"),
			response.Header().Get("X-Factory-Refused-By-Attempt"))
	}
	read := func(id string) string {
		request := httptest.NewRequest(http.MethodGet, endpoint, nil)
		request.Header.Set("X-Factory-Connect-Attempt", id)
		response := httptest.NewRecorder()
		connection.serveSignIn(response, request, host, ".", nil, noReservation, open)
		return fmt.Sprint(response.Code, " ", strings.TrimSpace(response.Body.String()))
	}
	if got := read("999"); !strings.HasPrefix(got, "404 ") {
		t.Fatalf("foreign attempt should be unavailable: %s", got)
	}
	if got := read(attempt); got != `200 {"state":"pending"}` {
		t.Fatalf("new attempt did not report pending: %s", got)
	}
	// A state outside the reviewed set, such as vendor output, is not relayed.
	events <- "owner@example.invalid"
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if read(attempt) == `200 {"state":"failed"}` {
			return
		}
	}
	t.Fatal("vendor outcome did not reach the console")
}

func TestSubscriptionReadbackReturnsOnlyClassifiedStatus(t *testing.T) {
	read := func(context.Context) []subscription.Account {
		return []subscription.Account{{ID: subscription.Claude, Provider: "Claude", Harness: "Claude Code", Verifiable: true, Status: subscription.SignedIn}}
	}
	response := httptest.NewRecorder()
	serveSubscriptions(response, httptest.NewRequest(http.MethodGet, "/api/providers/subscriptions", nil), t.TempDir(), read)
	var accounts []map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &accounts); err != nil || response.Code != http.StatusOK ||
		len(accounts) != 1 || len(accounts[0]) != 7 || accounts[0]["status"] != "signed-in" {
		t.Fatalf("unexpected subscription readback: %s, %v", response.Body, err)
	}
}

func TestSettingsOnlyConsoleReadsSavedConnectionAfterRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := providerconfig.Empty()
	config.Connections = []providerconfig.Connection{
		{ID: "openai", RouteID: providerconfig.BrokerRoute, CredentialRef: providerconfig.BrokerKeyRef, Enabled: true},
	}
	saved, err := providerconfig.Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}

	firstCode := checkSavedConnection(t, dir, saved, "")
	checkSavedConnection(t, dir, saved, firstCode)
}

func checkSavedConnection(t *testing.T, dir string, saved providerconfig.Snapshot, previousCode string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	output, writer := io.Pipe()
	stopped := make(chan error, 1)
	go func() {
		err := Serve(ctx, nil, false, dir, EvidenceSource{}, PreviewSource{}, writer)
		writer.CloseWithError(err)
		stopped <- err
	}()
	defer func() {
		cancel()
		output.Close()
		if err := <-stopped; err != nil {
			t.Error(err)
		}
	}()
	startup := bufio.NewScanner(output)
	if !startup.Scan() {
		t.Fatalf("console did not start: %v", startup.Err())
	}
	base := strings.TrimPrefix(startup.Text(), "Factory console: ")
	if !startup.Scan() {
		t.Fatal("console did not print an access code")
	}
	code := strings.TrimPrefix(startup.Text(), "Access code: ")
	if !startup.Scan() {
		t.Fatal("console did not finish printing startup instructions")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	getSettings := func(accessCode string) *http.Response {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"api/providers", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+accessCode)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	if previousCode != "" {
		previous := getSettings(previousCode)
		previous.Body.Close()
		if previous.StatusCode != http.StatusUnauthorized {
			t.Fatalf("restarted console accepted the previous access code: status %d", previous.StatusCode)
		}
	}
	response := getSettings(code)
	defer response.Body.Close()
	var view struct {
		Configured bool
		Settings   providerconfig.Snapshot
	}
	err := json.NewDecoder(response.Body).Decode(&view)
	if err != nil || response.StatusCode != http.StatusOK || !view.Configured ||
		view.Settings.Revision != saved.Revision || len(view.Settings.Config.Connections) != 1 ||
		view.Settings.Config.Connections[0] != saved.Config.Connections[0] {
		t.Fatalf("settings-only console did not load the saved connection: status %d, error %v", response.StatusCode, err)
	}
	return code
}

func TestProviderSaveRequiresCurrentSameOriginSession(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8123"
	const origin = "http://" + host
	router := handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", nil, false, dir, nil, EvidenceSource{}, PreviewSource{})
	settings := providerconfig.Snapshot{Config: providerconfig.Empty()}
	if settings.Config.IncludeGitSHA256Trials {
		t.Fatal("Git SHA-256 trials must be opt-in")
	}
	settings.Config.IncludeGitSHA256Trials = true
	settings.Config.Connections = []providerconfig.Connection{{ID: "fixture", RouteID: providerconfig.SyntheticRoute, Enabled: true}}
	settings.Config.Repositories = []providerconfig.Repository{
		{
			Scope:   contracts.Scope{ProjectID: "fixture", RepositoryID: "repo-a", SourceID: "native"},
			Allowed: []string{"fixture"}, Selection: "fixture",
			Release: &providerconfig.ReleasePolicy{Branch: "main", Strategy: "squash", PilotWindows: 3,
				Schedule: &providerconfig.PreviewSchedule{EveryWeeks: 1, FirstDate: "2026-12-11", Cutoff: "15:30", TimeZone: "America/Los_Angeles"}},
		},
		{
			Scope:   contracts.Scope{ProjectID: "fixture", RepositoryID: "repo-b", SourceID: "native"},
			Allowed: []string{},
			Release: &providerconfig.ReleasePolicy{Branch: "develop", Strategy: "rebase"},
		},
	}
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		origin, token string
		want          int
	}{
		{origin, "", http.StatusUnauthorized},
		{"", "fixture-session", http.StatusForbidden},
		{"http://example.invalid", "fixture-session", http.StatusForbidden},
		{origin, "fixture-session", http.StatusOK},
		{origin, "fixture-session", http.StatusConflict},
	} {
		request := httptest.NewRequest("PUT", origin+"/api/providers", bytes.NewReader(data))
		request.Header.Set("Origin", check.origin)
		request.Header.Set("Authorization", "Bearer "+check.token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != check.want {
			t.Fatalf("save returned %d, expected %d", response.Code, check.want)
		}
	}
	// A new console session reads the same preferences through the owner store.
	reopened := handler(newSubscriptionPrompts(t.Context()), host, "restarted-session", nil, false, dir, nil, EvidenceSource{}, PreviewSource{})
	request := httptest.NewRequest("GET", origin+"/api/providers", nil)
	request.Header.Set("Authorization", "Bearer restarted-session")
	response := httptest.NewRecorder()
	reopened.ServeHTTP(response, request)
	var view providerView
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &view) != nil {
		t.Fatalf("settings readback failed: %d", response.Code)
	}
	if !view.Settings.Config.IncludeGitSHA256Trials {
		t.Fatal("reopened settings lost the installation trial preference")
	}
	got, err := json.Marshal(view.Settings.Config.Repositories)
	want, _ := json.Marshal(settings.Config.Repositories)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("reopened settings changed repository preferences")
	}
	calendars := view.ReleaseCalendars
	if len(calendars) != 2 || calendars[0].Scope != view.Settings.Config.Repositories[0].Scope ||
		calendars[0].Mode != "scheduled" || calendars[0].Revision != view.Settings.Revision ||
		calendars[1].Mode != "manual" || calendars[1].Next != nil {
		t.Fatalf("settings report lost the scoped release calendars: %+v", calendars)
	}
}

func TestBrowserPolicyApprovalUsesThePreviousEditor(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	public, secret, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}
	config := providerconfig.Empty()
	config.Repositories = []providerconfig.Repository{{Scope: scope, Allowed: []string{}, Release: &providerconfig.ReleasePolicy{
		Branch: "main", Strategy: "squash", PolicyEditor: &contracts.LocalReviewAuthority{
			Principal: "operator", PublicKey: base64.StdEncoding.EncodeToString(public),
		},
	}}}
	first, err := providerconfig.Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	config.Repositories[0].Release.PilotWindows = 3
	change := struct {
		providerconfig.Snapshot
		Approvals []providerconfig.PolicyApproval `json:"policy_approvals,omitempty"`
	}{Snapshot: providerconfig.Snapshot{Revision: first.Revision, Config: config}}
	const host = "127.0.0.1:8123"
	const origin = "http://" + host
	router := handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", nil, false, dir, nil, EvidenceSource{}, PreviewSource{})
	call := func(method, requestOrigin string) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(change)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, origin+"/api/providers", bytes.NewReader(data))
		r.Header.Set("Origin", requestOrigin)
		r.Header.Set("Authorization", "Bearer fixture-session")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	if w := call(http.MethodPost, "http://foreign.invalid"); w.Code != http.StatusForbidden {
		t.Fatal("foreign origin could preview a policy change")
	}
	w := call(http.MethodPost, origin)
	var plan []providerconfig.PolicyChangePreview
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &plan) != nil || len(plan) != 1 {
		t.Fatalf("policy preview failed: %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodPut, origin); w.Code != http.StatusForbidden {
		t.Fatal("unsigned browser settings save was accepted")
	}
	message, err := base64.StdEncoding.DecodeString(plan[0].Message)
	if err != nil {
		t.Fatal(err)
	}
	change.Approvals = []providerconfig.PolicyApproval{{Scope: scope,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(secret, message))}}
	if w := call(http.MethodPut, origin); w.Code != http.StatusOK {
		t.Fatalf("signed browser settings save was refused: %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodPut, origin); w.Code != http.StatusConflict {
		t.Fatal("stale browser signature was accepted twice")
	}
}

func TestCandidateEvidenceReadsExactDemoSourceOnDemand(t *testing.T) {
	const host = "127.0.0.1:8123"
	router := handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", nil, true, "", nil, EvidenceSource{}, PreviewSource{})
	run := demoSnapshot(time.Now().UTC()).Sources[0].Runs[0]
	requestURL := "/api/work/review?source=1&request=" + run.RequestSHA256 +
		"&run=" + run.Run.RunID + "&candidate=" + run.CandidateRevision
	for _, check := range []struct {
		path     string
		token    string
		status   int
		wantDiff bool
	}{
		{requestURL, "", http.StatusUnauthorized, false},
		{requestURL, "fixture-session", http.StatusOK, false},
		{requestURL + "&evidence=" + run.EvidenceSHA256, "fixture-session", http.StatusOK, true},
		{requestURL + "&evidence=" + run.RequestSHA256, "fixture-session", http.StatusNotFound, false},
	} {
		request := httptest.NewRequest(http.MethodGet, "http://"+host+check.path, nil)
		if check.token != "" {
			request.Header.Set("Authorization", "Bearer "+check.token)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != check.status || bytes.Contains(response.Body.Bytes(), []byte("unified_diff")) != check.wantDiff {
			t.Fatalf("expected status %d and diff=%t, received %d %s", check.status, check.wantDiff, response.Code, response.Body)
		}
	}
}

func TestDeliveryPreviewRequiresSessionAndReadsSelectedSource(t *testing.T) {
	const host = "127.0.0.1:8123"
	const digest = "1111111111111111111111111111111111111111111111111111111111111111"
	const route = "/api/work/preview?source=2&request=" + digest + "&run="
	var reads int
	read := func(_ context.Context, socket, request, run string) (any, error) {
		reads++
		if socket != "/private/second.sock" || request != digest {
			t.Fatalf("unexpected preview scope %q %q", socket, request)
		}
		if run != "selected-run" {
			return nil, errors.New("private evidence path")
		}
		return map[string]string{"state": "WAITING_PLAN"}, nil
	}
	router := handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", []string{"/private/first.sock", "/private/second.sock"}, false,
		"", nil, EvidenceSource{}, PreviewSource{Requests: []string{digest}, Read: read})
	for _, check := range []struct {
		name, path string
		session    bool
		status     int
		wantReads  int
	}{
		{"anonymous", route + "selected-run", false, http.StatusUnauthorized, 0},
		{"unknown source", "/api/work/preview?source=3&request=" + digest + "&run=selected-run", true, http.StatusBadRequest, 0},
		{"selected source", route + "selected-run", true, http.StatusOK, 1},
		{"different run", route + "wrong-run", true, http.StatusConflict, 2},
	} {
		t.Run(check.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "http://"+host+check.path, nil)
			if check.session {
				request.Header.Set("Authorization", "Bearer fixture-session")
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != check.status || reads != check.wantReads {
				t.Fatalf("got status %d and %d reads, want %d and %d", response.Code, reads, check.status, check.wantReads)
			}
			if bytes.Contains(response.Body.Bytes(), []byte("private evidence path")) {
				t.Fatal("private diagnostic escaped the preview endpoint")
			}
		})
	}
}

func TestProviderSettingsRejectAndDoNotEchoRawCredentials(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const origin = "http://127.0.0.1:8123"
	const marker = "sk-synthetic-browser-custody-123456789"
	config := providerconfig.Empty()
	config.Connections = []providerconfig.Connection{{ID: "fixture", RouteID: providerconfig.BrokerRoute,
		CredentialRef: providerconfig.BrokerKeyRef, Enabled: true}}
	saved, err := providerconfig.Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	handler := handler(newSubscriptionPrompts(t.Context()), "127.0.0.1:8123", "fixture-session", nil, false, dir, nil, EvidenceSource{}, PreviewSource{})
	for _, field := range []string{"credential_ref", "api_key", "endpoint"} {
		t.Run(field, func(t *testing.T) {
			connection := map[string]any{"id": "fixture", "route_id": providerconfig.BrokerRoute, "enabled": true,
				"credential_ref": providerconfig.BrokerKeyRef}
			connection[field] = marker
			if field == "endpoint" {
				connection[field] = "https://user:" + marker + "@example.invalid"
			}
			raw, err := json.Marshal(map[string]any{
				"revision": saved.Revision,
				"config":   map[string]any{"schema_version": contracts.Version, "connections": []any{connection}, "repositories": []any{}},
			})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPut, origin+"/api/providers", bytes.NewReader(raw))
			request.Header.Set("Authorization", "Bearer fixture-session")
			request.Header.Set("Origin", origin)
			request.Header.Set("Content-Type", "application/json")
			reply := httptest.NewRecorder()
			handler.ServeHTTP(reply, request)
			if reply.Code != http.StatusBadRequest || bytes.Contains(reply.Body.Bytes(), []byte(marker)) ||
				reply.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("provider data was accepted or reflected, status %d", reply.Code)
			}
			current, err := providerconfig.Load(dir)
			if err != nil || current.Revision != saved.Revision {
				t.Fatalf("rejected request changed the saved settings: %v", err)
			}
		})
	}
}

func TestSubscriptionSignInChecksStatusOnTheServerBeforeReplacing(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + signInPath + "claude"
	var connection nativeConnection
	current, opened := subscription.SignedOut, 0
	status := func(context.Context) string { return current }
	open := func(context.Context, *subscription.Reservation, string) (<-chan string, error) {
		opened++
		return make(chan string), nil
	}
	start := func(confirmation ...string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, endpoint, nil)
		request.Header.Set("Origin", "http://"+host)
		for _, value := range confirmation {
			request.Header.Add(confirmationHeader, value)
		}
		response := httptest.NewRecorder()
		connection.serveSignIn(response, request, host, t.TempDir(), status, noReservation, open)
		return response
	}
	// A credential that appeared after the browser's check is not replaced.
	current = subscription.SignedIn
	response := start()
	var body struct{ Status, Confirmation string }
	if response.Code != http.StatusPreconditionRequired || json.Unmarshal(response.Body.Bytes(), &body) != nil ||
		body.Status != subscription.SignedIn || len(body.Confirmation) < 32 || opened != 0 {
		t.Fatalf("replacement started without confirmation: %d %s", response.Code, response.Body)
	}
	// A wrong or repeated confirmation is refused and spends the issued one.
	if response := start("forged"); response.Code != http.StatusPreconditionRequired || opened != 0 {
		t.Fatalf("forged confirmation: %d", response.Code)
	}
	if response := start(body.Confirmation); response.Code != http.StatusPreconditionRequired || opened != 0 {
		t.Fatalf("spent confirmation was accepted: %d", response.Code)
	}
	_ = json.Unmarshal(response.Body.Bytes(), &body)
	response = start()
	_ = json.Unmarshal(response.Body.Bytes(), &body)
	if response := start(body.Confirmation, body.Confirmation); response.Code != http.StatusPreconditionRequired || opened != 0 {
		t.Fatalf("duplicated confirmation header: %d", response.Code)
	}
	response = start()
	_ = json.Unmarshal(response.Body.Bytes(), &body)
	connection.confirmationExpires = time.Now().Add(-time.Second)
	if response := start(body.Confirmation); response.Code != http.StatusPreconditionRequired || opened != 0 {
		t.Fatalf("expired confirmation: %d", response.Code)
	}
	// A confirmation covers only the state it warned about.
	current = subscription.SignedIn
	response = start()
	_ = json.Unmarshal(response.Body.Bytes(), &body)
	current = subscription.OtherCredential
	response = start(body.Confirmation)
	var changed struct{ Status, Confirmation string }
	if response.Code != http.StatusPreconditionRequired || json.Unmarshal(response.Body.Bytes(), &changed) != nil ||
		changed.Status != subscription.OtherCredential || changed.Confirmation == body.Confirmation || opened != 0 {
		t.Fatalf("changed credential was replaced on an old confirmation: %d %s", response.Code, response.Body)
	}
	// A provider whose earlier harness may still run is refused outright.
	current = subscription.StopUnconfirmed
	if response := start(changed.Confirmation); response.Code != http.StatusConflict || opened != 0 {
		t.Fatalf("stop-unconfirmed provider: %d", response.Code)
	}
	// An unreadable state needs confirmation too.
	current = subscription.Unconfirmed
	response = start()
	_ = json.Unmarshal(response.Body.Bytes(), &body)
	if response.Code != http.StatusPreconditionRequired || body.Status != subscription.Unconfirmed {
		t.Fatalf("unconfirmed state: %d", response.Code)
	}
	if response := start(body.Confirmation); response.Code != http.StatusAccepted || opened != 1 {
		t.Fatalf("confirmed replacement did not start: %d", response.Code)
	}
	// A harness that reads signed out starts without confirmation.
	var fresh nativeConnection
	current = subscription.SignedOut
	request := httptest.NewRequest(http.MethodPost, endpoint, nil)
	request.Header.Set("Origin", "http://"+host)
	recorder := httptest.NewRecorder()
	fresh.serveSignIn(recorder, request, host, t.TempDir(), status, noReservation, open)
	if recorder.Code != http.StatusAccepted || opened != 2 {
		t.Fatalf("signed-out sign-in: %d", recorder.Code)
	}
}

func TestCancelledConfirmationRecheckStartsNoSignIn(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + signInPath + "claude"
	var connection nativeConnection
	opened := 0
	open := func(context.Context, *subscription.Reservation, string) (<-chan string, error) {
		opened++
		return make(chan string), nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancelling := false
	status := func(context.Context) string {
		if cancelling {
			cancel() // the page reloads while the recheck runs
		}
		return subscription.Unconfirmed
	}
	post := func(ctx context.Context, confirmation string) *httptest.ResponseRecorder {
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
		request.Header.Set("Origin", "http://"+host)
		if confirmation != "" {
			request.Header.Set(confirmationHeader, confirmation)
		}
		response := httptest.NewRecorder()
		connection.serveSignIn(response, request, host, t.TempDir(), status, noReservation, open)
		return response
	}
	var body struct{ Status, Confirmation string }
	if response := post(t.Context(), ""); json.Unmarshal(response.Body.Bytes(), &body) != nil || body.Confirmation == "" {
		t.Fatalf("no confirmation issued: %d", response.Code)
	}
	cancelling = true
	post(ctx, body.Confirmation)
	if opened != 0 {
		t.Fatal("a cancelled recheck authorized the replacement")
	}
}

// The sign-in receives the status the server checked and the operator
// confirmed, so nothing reads the harness again after the confirmation.
func TestSignInStartsFromTheConfirmedStatus(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + signInPath + "claude"
	var got []string
	open := func(_ context.Context, _ *subscription.Reservation, before string) (<-chan string, error) {
		got = append(got, before)
		return make(chan string), nil
	}
	post := func(connection *nativeConnection, status func(context.Context) string, confirmation string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, endpoint, nil)
		request.Header.Set("Origin", "http://"+host)
		if confirmation != "" {
			request.Header.Set(confirmationHeader, confirmation)
		}
		response := httptest.NewRecorder()
		connection.serveSignIn(response, request, host, t.TempDir(), status, noReservation, open)
		return response
	}
	var replaced nativeConnection
	signedIn := func(context.Context) string { return subscription.SignedIn }
	var body struct{ Status, Confirmation string }
	_ = json.Unmarshal(post(&replaced, signedIn, "").Body.Bytes(), &body)
	if response := post(&replaced, signedIn, body.Confirmation); response.Code != http.StatusAccepted {
		t.Fatalf("confirmed replacement: %d", response.Code)
	}
	var fresh nativeConnection
	post(&fresh, func(context.Context) string { return subscription.SignedOut }, "")
	var app nativeConnection
	post(&app, nil, "")
	if want := []string{subscription.SignedIn, subscription.SignedOut, ""}; !slices.Equal(got, want) {
		t.Fatalf("sign-ins started from %q, want %q", got, want)
	}
}

// A second request while an attempt is pending is refused before the harness
// is read, so it cannot act on a status read just before the first attempt
// saves a credential.
func TestSignInRefusedWhileAnAttemptIsPending(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + signInPath + "codex"
	reads := 0
	status := func(context.Context) string { reads++; return subscription.SignedOut }
	results := make(chan string, 1)
	open := func(context.Context, *subscription.Reservation, string) (<-chan string, error) { return results, nil }
	var connection nativeConnection
	post := func() int {
		request := httptest.NewRequest(http.MethodPost, endpoint, nil)
		request.Header.Set("Origin", "http://"+host)
		response := httptest.NewRecorder()
		connection.serveSignIn(response, request, host, t.TempDir(), status, noReservation, open)
		return response.Code
	}
	if code := post(); code != http.StatusAccepted {
		t.Fatalf("first sign-in: %d", code)
	}
	if code := post(); code != http.StatusConflict || reads != 1 {
		t.Fatalf("second sign-in while pending: %d after %d status reads", code, reads)
	}
	results <- "ready"
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		connection.mu.Lock()
		state := connection.state
		connection.mu.Unlock()
		if state != "pending" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("attempt did not finish")
		}
	}
	if code := post(); code != http.StatusAccepted || reads != 2 {
		t.Fatalf("sign-in after the attempt finished: %d after %d status reads", code, reads)
	}
}

// noReservation stands in for the profile reservation in handler tests, which
// never touch a vendor profile.
func noReservation() (*subscription.Reservation, error) { return nil, nil }

// The reservation is taken before the status check. A busy reservation
// refuses the request without reading the harness, and a sign-in the
// operator must still confirm gives the reservation back.
func TestSignInReservesBeforeReadingStatus(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + signInPath + "codex"
	reads, reserved := 0, 0
	status := func(context.Context) string { reads++; return subscription.SignedIn }
	open := func(context.Context, *subscription.Reservation, string) (<-chan string, error) {
		t.Fatal("sign-in started without confirmation")
		return nil, nil
	}
	causedBy := ""
	post := func(reserve reserveSignIn) int {
		request := httptest.NewRequest(http.MethodPost, endpoint, nil)
		request.Header.Set("Origin", "http://"+host)
		response := httptest.NewRecorder()
		connection := nativeConnection{attempt: 3, state: "signed-in"}
		connection.serveSignIn(response, request, host, t.TempDir(), status, reserve, open)
		causedBy = response.Header().Get("X-Factory-Refused-By-Attempt")
		return response.Code
	}
	busy := func() (*subscription.Reservation, error) { return nil, subscription.ErrBusy }
	// A profile held elsewhere is not caused by this console's ended attempt.
	if code := post(busy); code != http.StatusConflict || reads != 0 || causedBy != "" {
		t.Fatalf("busy profile: %d after %d status reads, refused by %q", code, reads, causedBy)
	}
	free := func() (*subscription.Reservation, error) { reserved++; return nil, nil }
	if code := post(free); code != http.StatusPreconditionRequired || reads != 1 || reserved != 1 {
		t.Fatalf("replacement warning: %d, %d reads, %d reservations", code, reads, reserved)
	}
}

// A Claude sign-in the server starts leaves a file check in server state. It
// cannot be acknowledged while the sign-in runs or after a stop that was not
// confirmed, and is cleared by acknowledging its attempt once it has ended.
func TestClaudeFileCheckIsKeptUntilAcknowledgedAfterTheSignInEnds(t *testing.T) {
	const host = "127.0.0.1:8123"
	connection := nativeConnection{fileCheck: true}
	read := func() (pending, ended bool, attempt string) {
		request := httptest.NewRequest(http.MethodGet, "http://"+host+fileCheckPath, nil)
		response := httptest.NewRecorder()
		connection.serveFileCheck(response, request, host)
		var body struct {
			Pending bool
			Ended   bool
			Attempt string
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Pending, body.Ended, body.Attempt
	}
	acknowledge := func(attempt string) int {
		request := httptest.NewRequest(http.MethodPost, "http://"+host+fileCheckPath, nil)
		request.Header.Set("Origin", "http://"+host)
		request.Header.Set("X-Factory-Connect-Attempt", attempt)
		response := httptest.NewRecorder()
		connection.serveFileCheck(response, request, host)
		return response.Code
	}
	finish := func(results chan string, state string) {
		results <- state
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			connection.mu.Lock()
			current := connection.state
			connection.mu.Unlock()
			if current != "pending" {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("attempt did not finish")
			}
		}
	}
	if pending, _, _ := read(); pending {
		t.Fatal("check pending before any sign-in")
	}
	start := func() chan string {
		results := make(chan string, 1)
		connection.mu.Lock()
		connection.follow(httptest.NewRecorder(), results, "ready", subscription.StopUnconfirmed)
		connection.mu.Unlock()
		return results
	}
	results := start()
	pending, ended, attempt := read()
	if !pending || ended || attempt == "" {
		t.Fatalf("running sign-in: pending %t ended %t attempt %q", pending, ended, attempt)
	}
	if code := acknowledge(attempt); code != http.StatusConflict {
		t.Fatalf("acknowledged while running: %d", code)
	}
	finish(results, subscription.StopUnconfirmed)
	if _, ended, _ := read(); ended || acknowledge(attempt) != http.StatusConflict {
		t.Fatal("check could be acknowledged after an unconfirmed stop")
	}
	results = start()
	_, _, attempt = read()
	finish(results, "ready")
	if _, ended, _ := read(); !ended {
		t.Fatal("ended sign-in reported running")
	}
	if code := acknowledge("1"); code != http.StatusNotFound {
		t.Fatalf("acknowledged an earlier attempt: %d", code)
	}
	if code := acknowledge(attempt); code != http.StatusNoContent {
		t.Fatalf("acknowledgement: %d", code)
	}
	if pending, _, _ := read(); pending {
		t.Fatal("check still pending after acknowledgement")
	}
}

// A page that did not start the latest attempt, such as one reloaded during a
// sign-in, can learn it and follow it. Nothing else is reported.
func TestSignInReadbackNamesTheLatestAttemptForAReloadedPage(t *testing.T) {
	const host = "127.0.0.1:8123"
	const endpoint = "http://" + host + signInPath + "codex"
	var connection nativeConnection
	events := make(chan string, 1)
	open := func(context.Context, *subscription.Reservation, string) (<-chan string, error) { return events, nil }
	latest := func() string {
		request := httptest.NewRequest(http.MethodGet, endpoint, nil)
		response := httptest.NewRecorder()
		connection.serveSignIn(response, request, host, ".", nil, noReservation, open)
		return fmt.Sprint(response.Code, " ", strings.TrimSpace(response.Body.String()))
	}
	if got := latest(); got != `200 {"attempt":"","state":""}` {
		t.Fatalf("before any sign-in: %s", got)
	}
	request := httptest.NewRequest(http.MethodPost, endpoint, nil)
	request.Header.Set("Origin", "http://"+host)
	response := httptest.NewRecorder()
	connection.serveSignIn(response, request, host, t.TempDir(), nil, noReservation, open)
	attempt := response.Header().Get("X-Factory-Connect-Attempt")
	if response.Code != http.StatusAccepted || attempt == "" {
		t.Fatalf("sign-in not started: %d", response.Code)
	}
	if got, want := latest(), `200 {"attempt":"`+attempt+`","state":"pending"}`; got != want {
		t.Fatalf("pending attempt: got %s, want %s", got, want)
	}
	events <- "unconfirmed"
	want := `200 {"attempt":"` + attempt + `","state":"unconfirmed"}`
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if latest() == want {
			return
		}
	}
	t.Fatalf("ended attempt: %s", latest())
}

func TestInvolvementPreviewIsReadOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8123"
	router := handler(newSubscriptionPrompts(t.Context()), host, "fixture-session", nil, false, dir, nil, EvidenceSource{}, PreviewSource{})
	config := providerconfig.Empty()
	config.Involvement = providerconfig.Involvement{"push": "automatic"}
	config.Budget = &contracts.BudgetPolicy{
		Installation: contracts.BudgetLimits{Task: 80, Daily: 100, Monthly: 150, Warning: 75},
		Providers:    map[string]contracts.BudgetLimits{}, Repositories: []contracts.RepositoryBudget{},
	}
	for _, tc := range []struct {
		method, rev string
		code        int
	}{{"POST", "", 200}, {"POST", "stale", 409}, {"PUT", "", 400}} {
		body, _ := json.Marshal(map[string]any{"config": config, "revision": tc.rev, "preview_involvement": true})
		req := httptest.NewRequest(tc.method, "http://"+host+"/api/providers", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture-session")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+host)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatal(w.Code, w.Body.String())
		}
		if tc.code == 200 {
			expected, _ := providerconfig.PreviewInvolvement(providerconfig.Snapshot{}, config)
			raw, _ := json.Marshal(expected)
			if !bytes.Equal(bytes.TrimSpace(w.Body.Bytes()), raw) {
				t.Fatal(w.Body.String())
			}
		}
	}
	saved, err := providerconfig.Load(dir)
	if err != nil || saved.Revision != "" {
		t.Fatal(saved, err)
	}
}
