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
