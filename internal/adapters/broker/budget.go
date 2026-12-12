package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Budget reads or explicitly replaces only the secondary ceilings. A failed
// write has an unknown outcome until the caller reads the broker again.
func Budget(ctx context.Context, change *contracts.BudgetChange) (*contracts.BudgetReport, error) {
	path, uid := controlEndpoint()
	unavailable := errors.New("broker budget unconfirmed")
	if path == "" {
		return nil, unavailable
	}
	method := http.MethodGet
	var buf bytes.Buffer
	if change != nil {
		if !change.Policy.Valid() || json.NewEncoder(&buf).Encode(change) != nil {
			return nil, unavailable
		}
		method = http.MethodPut
	}
	ctx, cancel := context.WithTimeout(ctx, brokerRevokeWindow)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://broker.invalid/v1/control/budget", &buf)
	if err != nil {
		return nil, unavailable
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	resp, err := controlTransport(path, uid).RoundTrip(req)
	if err != nil {
		return nil, unavailable
	}
	defer resp.Body.Close()
	const limit = 65536
	var out contracts.BudgetReport
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.StatusCode != 200 || err != nil || len(raw) > limit || json.Unmarshal(raw, &out) != nil || out.Lifetime <= 0 || out.Reserved < 0 || out.Reserved > out.Lifetime ||
		((out.Revision != "" || out.PolicySHA256 != "") && (!contracts.IsDigest(out.Revision) || !contracts.IsDigest(out.PolicySHA256))) {
		return nil, unavailable
	}
	return &out, nil
}
