package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestBudgetControlRequiresCurrentRevisionAndController(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, guard := filepath.Join(base, "state"), filepath.Join(base, "guard")
	for _, dir := range []string{root, guard} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := brokerpolicy.Initialize(root, guard, 100); err != nil {
		t.Fatal(err)
	}
	const controller = uint32(20001)
	acl := func(*os.File) bool { return true }
	policy, err := brokerpolicy.OpenDedicated(t.Context(), root, guard, controller, acl, acl)
	if err != nil {
		t.Fatal(err)
	}
	handler := budgetControl(policy, http.NotFoundHandler())
	cmd := contracts.BudgetChange{Policy: contracts.BudgetPolicy{Installation: contracts.BudgetLimits{Warning: 75}, Providers: map[string]contracts.BudgetLimits{}, Repositories: []contracts.RepositoryBudget{}}}
	raw, _ := json.Marshal(cmd)
	for _, tc := range []struct {
		uid    uint32
		method string
		body   []byte
		code   int
	}{
		{0, "PUT", raw, 403}, {controller + 1, "PUT", raw, 409}, {controller, "PUT", []byte("{}"), 400}, {controller, "PUT", raw, 200},
		{controller, "PUT", raw, 409}, {controller, "GET", nil, 200},
	} {
		req := httptest.NewRequest(tc.method, "/v1/control/budget", bytes.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.uid != 0 {
			req = req.WithContext(brokerConnContext(req.Context(), &quotaConn{uid: tc.uid}))
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != tc.code {
			t.Fatalf("expected %d, got %d", tc.code, out.Code)
		}
		if out.Code == 200 {
			var report contracts.BudgetReport
			if json.Unmarshal(out.Body.Bytes(), &report) != nil || !contracts.IsDigest(report.Revision) || report.Lifetime != 100 || report.Reserved != 0 {
				t.Fatal("bad readback")
			}
		}
	}
}

func TestAttemptReadIsRestrictedAndCannotChangeTheBudget(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, guard := filepath.Join(base, "state"), filepath.Join(base, "guard")
	for _, d := range []string{root, guard} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := brokerpolicy.Initialize(root, guard, 100); err != nil {
		t.Fatal(err)
	}
	const controller = uint32(20001)
	acl := func(*os.File) bool { return true }
	p, err := brokerpolicy.OpenDedicated(t.Context(), root, guard, controller, acl, acl)
	if err != nil {
		t.Fatal(err)
	}
	h := budgetControl(p, http.NotFoundHandler())
	pin := contracts.SHA256([]byte("fixture"))
	raw, _ := json.Marshal([]string{pin})
	repeated, _ := json.Marshal([]string{pin, pin})
	for _, tc := range []struct {
		uid    uint32
		method string
		body   []byte
		status int
	}{
		{0, "POST", raw, 403}, {controller + 1, "POST", raw, 409}, {controller, "PUT", raw, 405},
		{controller, "POST", repeated, 400}, {controller, "POST", []byte("[]"), 400},
		{controller, "POST", []byte("{}"), 400}, {controller, "POST", raw, 200},
	} {
		req := httptest.NewRequest(tc.method, "/v1/control/attempt-spend", bytes.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.uid != 0 {
			req = req.WithContext(brokerConnContext(req.Context(), &quotaConn{uid: tc.uid}))
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != tc.status || tc.status == 200 && (out.Body.String() != "[]\n" || out.Header().Get("Cache-Control") != "no-store") {
			t.Fatal(tc.status, out.Code, out.Body.String())
		}
	}
	report, err := p.Budget(t.Context(), controller, nil)
	if err != nil || report.Reserved != 0 || report.Revision != "" || report.Lifetime != 100 {
		t.Fatal("unexpected write", report, err)
	}
}
