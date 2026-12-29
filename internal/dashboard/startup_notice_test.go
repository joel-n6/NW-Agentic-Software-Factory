package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

const noticeTestHost = "127.0.0.1:8123"

func noticeTestHandler(t *testing.T, source StartupNoticeSource) http.Handler {
	t.Helper()
	prompts := newSubscriptionPrompts(t.Context())
	t.Cleanup(prompts.close)
	return handlerWithStartupNotice(prompts, noticeTestHost, "session", nil, false, "", nil, EvidenceSource{}, PreviewSource{}, source)
}

func noticeTestRequest(method, body string) *http.Request {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, "http://"+noticeTestHost+"/api/startup-notice", reader)
	r.Header.Set("Authorization", "Bearer session")
	if method == http.MethodPost {
		r.Header.Set("Origin", "http://"+noticeTestHost)
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func noticeTestBinding() operator.NoticeBinding {
	return operator.NoticeBinding{
		Scope:        contracts.Scope{ProjectID: "demo", RepositoryID: "factory", SourceID: "github"},
		Revision:     contracts.SHA256([]byte("revision")),
		Installation: contracts.SHA256([]byte("installation")),
		ServiceUID:   502,
		OperatorUID:  501,
	}
}

func TestStartupNoticeRejectsUnauthorizedAndStaleAcknowledgments(t *testing.T) {
	binding := noticeTestBinding()
	key := startupNoticeKey{ID: contracts.SHA256([]byte("notice")), Repository: binding.Scope.RepositoryID, Revision: binding.Revision}
	raw, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	router := noticeTestHandler(t, StartupNoticeSource{Binding: binding, Lookup: func(context.Context, string) (operator.NoticeView, error) {
		t.Fatal("called notice service on invalid request")
		return operator.NoticeView{}, nil
	}})
	for _, tc := range []struct {
		name   string
		method string
		body   string
		edit   func(*http.Request)
		status int
	}{
		{"read requires session", http.MethodGet, "", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"write requires session", http.MethodPost, string(raw), func(r *http.Request) { r.Header.Add("Authorization", "Bearer session") }, 401},
		{"wrong host", http.MethodPost, string(raw), func(r *http.Request) { r.Host = "example.invalid" }, 421},
		{"wrong origin", http.MethodPost, string(raw), func(r *http.Request) { r.Header.Set("Origin", "http://example.invalid") }, 403},
		{"duplicate origin", http.MethodPost, string(raw), func(r *http.Request) { r.Header.Add("Origin", r.Header.Get("Origin")) }, 403},
		{"wrong content type", http.MethodPost, string(raw), func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
		{"query has no authority", http.MethodGet, "", func(r *http.Request) { r.URL.RawQuery = "id=" + key.ID }, 400},
		{"get has no body", http.MethodGet, string(raw), nil, 400},
		{"wrong method", http.MethodPut, string(raw), nil, 405},
		{"stale revision", http.MethodPost, strings.ReplaceAll(string(raw), key.Revision, key.ID), nil, 409},
		{"other repository", http.MethodPost, strings.ReplaceAll(string(raw), `"factory"`, `"other"`), nil, 409},
		{"duplicate identity", http.MethodPost, strings.ReplaceAll(string(raw), "{", `{"id":"first",`), nil, 400},
		{"extra action", http.MethodPost, strings.ReplaceAll(string(raw), "{", `{"action":"resume",`), nil, 400},
		{"oversize", http.MethodPost, strings.Repeat(" ", 1025), nil, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := noticeTestRequest(tc.method, tc.body)
			if tc.edit != nil {
				tc.edit(r)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("unexpected response %d and headers %v", w.Code, w.Header())
			}
		})
	}
}

func TestStartupNoticeReadAndAcknowledge(t *testing.T) {
	binding := noticeTestBinding()
	id := contracts.SHA256([]byte("notice"))
	at := time.Date(2026, 12, 1, 2, 3, 4, 0, time.UTC)
	key := startupNoticeKey{ID: id, Repository: binding.Scope.RepositoryID, Revision: binding.Revision}
	raw, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	var requests []string
	router := noticeTestHandler(t, StartupNoticeSource{Binding: binding, Lookup: func(ctx context.Context, got string) (operator.NoticeView, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing callback deadline")
		}
		requests = append(requests, got)
		return operator.NoticeView{ID: id, Reason: "preflight_unavailable", At: at, Acknowledged: got != ""}, nil
	}})
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		var body string
		if method == http.MethodPost {
			body = string(raw)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, noticeTestRequest(method, body))
		var got struct{ Notice startupNoticeReply }
		want := startupNoticeReply{startupNoticeKey: key, Reason: "preflight_unavailable", At: at, Acknowledged: method == http.MethodPost}
		if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Notice != want {
			t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
		}
	}
	if len(requests) != 2 || requests[0] != "" || requests[1] != id {
		t.Fatal("unexpected service request")
	}
}

func TestStartupNoticeMissingAndUnavailable(t *testing.T) {
	binding := noticeTestBinding()
	for _, tc := range []struct {
		name   string
		lookup func(context.Context, string) (operator.NoticeView, error)
		status int
	}{
		{"unconfigured", nil, 200},
		{"empty", func(context.Context, string) (operator.NoticeView, error) {
			return operator.NoticeView{}, operator.ErrNoStartupNotice
		}, 200},
		{"unavailable", func(context.Context, string) (operator.NoticeView, error) {
			return operator.NoticeView{}, errors.New("private detail")
		}, 503},
		{"invalid view", func(context.Context, string) (operator.NoticeView, error) {
			return operator.NoticeView{Reason: "private detail", ID: binding.Revision, At: time.Now().UTC()}, nil
		}, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := noticeTestHandler(t, StartupNoticeSource{Binding: binding, Lookup: tc.lookup})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, noticeTestRequest(http.MethodGet, ""))
			if w.Code != tc.status || strings.Contains(w.Body.String(), "private detail") ||
				(tc.status == 200 && w.Body.String() != "{\"notice\":null}\n") {
				t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestNoticeClaimIsDistinctFromAcknowledgment(t *testing.T) {
	b := noticeTestBinding()
	key := startupNoticeKey{ID: contracts.SHA256([]byte("claim")), Repository: b.Scope.RepositoryID, Revision: b.Revision}
	raw, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	router := noticeTestHandler(t, StartupNoticeSource{
		Binding: b,
		Lookup: func(context.Context, string) (operator.NoticeView, error) {
			t.Fatal("announcement used acknowledgment path")
			return operator.NoticeView{}, nil
		},
		Claim: func(ctx context.Context, id string) (bool, error) {
			if _, ok := ctx.Deadline(); !ok || id != key.ID {
				t.Fatal("invalid claim")
			}
			calls++
			return calls == 1, nil
		},
	})
	for _, tc := range []struct {
		name   string
		edit   func(*http.Request)
		status int
	}{
		{"no token", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"wrong origin", func(r *http.Request) { r.Header.Set("Origin", "https://example.invalid") }, 403},
		{"GET", func(r *http.Request) { r.Method = "GET"; r.Body = http.NoBody }, 405},
		{"wrong revision", func(r *http.Request) {
			r.Body = io.NopCloser(strings.NewReader(strings.Replace(string(raw), key.Revision, key.ID, 1)))
		}, 409},
		{"winner", nil, 200}, {"second tab", nil, 200},
	} {
		r := noticeTestRequest("POST", string(raw))
		r.URL.Path = noticeClaimPath
		if tc.edit != nil {
			tc.edit(r)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal(tc.name, w.Code)
		}
		if tc.status != 200 {
			if calls != 0 {
				t.Fatal("invalid request consumed notification")
			}
			continue
		}
		var reply struct {
			ID       string
			Announce bool
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.ID != key.ID || reply.Announce != (tc.name == "winner") {
			t.Fatal(tc.name, reply)
		}
	}
}

func TestMergedTrialIsHistoryOnly(t *testing.T) {
	b := noticeTestBinding()
	digest := contracts.SHA256([]byte("fixture"))
	refs := contracts.TrialReferences{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 1}, Application: 2, Code: 3, Security: 4, Checks: [7]string{"5", "6", "7", "8", "9", "10", "9007199254740993"}}
	trial := operator.TrialNotice{Issue: 1, Pull: 2, Base: "ab", Head: "cd", Merged: "ef", References: refs, Record: digest, Policy: digest, Evidence: digest}
	router := noticeTestHandler(t, StartupNoticeSource{Binding: b, Lookup: func(context.Context, string) (operator.NoticeView, error) {
		return operator.NoticeView{ID: digest, ReadOnly: true, Trial: &trial, Reason: "trial_merged", At: time.Now().UTC()}, nil
	}})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, noticeTestRequest("GET", ""))
	var got struct {
		Notice  *startupNoticeReply
		History *startupNoticeReply
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Notice != nil || got.History == nil || got.History.Trial == nil || *got.History.Trial != trial {
		t.Fatal(w.Code, w.Body.String())
	}
	trial.References.Checks[6] = ""
	w = httptest.NewRecorder()
	router.ServeHTTP(w, noticeTestRequest("GET", ""))
	if w.Code != 503 {
		t.Fatal("missing policy result passed", w.Code)
	}
}
