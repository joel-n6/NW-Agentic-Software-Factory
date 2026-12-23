package main

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func budgetControl(p *brokerpolicy.Policy, other http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI == "/v1/control/attempt-spend" {
			attemptSpendControl(w, r, p)
			return
		}
		if r.RequestURI != "/v1/control/budget" {
			other.ServeHTTP(w, r)
			return
		}
		uid, ok := brokerPeerUID(r.Context())
		if !ok || uid == 0 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		const limit = 32768
		var change *contracts.BudgetChange
		if r.Method == http.MethodPut {
			if r.ContentLength <= 0 || r.ContentLength > limit || r.Header.Get("Content-Type") != "application/json" || len(r.TransferEncoding) != 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
			change = &contracts.BudgetChange{}
			if err != nil || int64(len(raw)) != r.ContentLength || jsoninput.DecodeBounded(raw, change, limit) != nil || !change.Policy.Valid() {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		} else if r.Method != http.MethodGet || r.ContentLength != 0 {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		report, err := p.Budget(r.Context(), uid, change)
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(report)
	})
}

// The body contains only the exact builder launch digests for one operator page.
func attemptSpendControl(w http.ResponseWriter, r *http.Request, p *brokerpolicy.Policy) {
	uid, ok := brokerPeerUID(r.Context())
	if !ok || uid == 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	const limit = 1024
	if r.ContentLength < 1 || r.ContentLength > limit || len(r.TransferEncoding) != 0 ||
		len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" ||
		len(r.Header.Values("Content-Encoding")) != 0 || len(r.Header.Values("Authorization")) != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	var pins []string
	if err != nil || int64(len(raw)) != r.ContentLength || jsoninput.DecodeBounded(raw, &pins, limit) != nil || !contracts.ValidSpendQuery(pins) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	rows, err := p.AttemptSpending(r.Context(), uid, pins)
	if err != nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(rows)
}
