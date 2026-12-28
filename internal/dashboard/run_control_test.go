package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func TestControlRunSession(t *testing.T) {
	binding := noticeTestBinding()
	q := operator.RunCommand{Target: contracts.SHA256([]byte("target")), Sequence: 3, Request: contracts.SHA256([]byte("pause")), Action: "pause"}
	raw, _ := json.Marshal(q)
	v := operator.RunView{Target: q.Target, Sequence: 3, State: "running", Expires: time.Now().UTC().Add(time.Hour), Pull: contracts.ReviewPullIdentity{Scope: binding.Scope, PullID: 1, PullNumber: 7, Base: binding.Revision, Head: q.Target}}
	calls := 0
	source := StartupNoticeSource{Binding: binding, Control: func(ctx context.Context, cmd operator.RunCommand) (operator.RunView, error) {
		calls++
		if cmd == (operator.RunCommand{}) {
			return v, nil
		}
		if cmd != q {
			t.Fatal(cmd)
		}
		v.Sequence++
		v.State = "paused"
		return v, nil
	}}
	router := noticeTestHandler(t, source)
	request := func(method, body string) *http.Request {
		r := noticeTestRequest(method, body)
		r.URL.Path = "/api/run-control"
		return r
	}
	for _, tc := range []struct {
		name   string
		modify func(*http.Request)
		body   string
		want   int
	}{
		{"session", func(r *http.Request) { r.Header.Del("Authorization") }, string(raw), 401},
		{"origin", func(r *http.Request) { r.Header.Set("Origin", "https://example.invalid") }, string(raw), 403},
		{"ambiguous", func(r *http.Request) { r.Header.Add("Origin", r.Header.Get("Origin")) }, string(raw), 403},
		{"query", func(r *http.Request) { r.URL.RawQuery = "action=stop" }, string(raw), 400},
		{"type", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, string(raw), 415},
		{"extra", nil, strings.Replace(string(raw), "{", `{"actor":501,`, 1), 400},
		{"empty", nil, "{}", 400},
		{"missing sequence", nil, strings.Replace(string(raw), `"sequence":3,`, "", 1), 400},
		{"unknown", nil, strings.Replace(string(raw), "pause", "merge", 1), 400},
	} {
		r := request(http.MethodPost, tc.body)
		if tc.modify != nil {
			tc.modify(r)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != tc.want || calls != 0 {
			t.Fatal(tc.name, w.Code, calls)
		}
	}
	for _, r := range []*http.Request{request(http.MethodGet, ""), request(http.MethodPost, string(raw))} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		var data operator.RunView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data != v {
			t.Fatal(w.Code, data, v)
		}
	}
	if calls != 2 || v.State != "paused" {
		t.Fatal(calls, v)
	}
}
