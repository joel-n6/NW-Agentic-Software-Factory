package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ObserveAttemptSpend adds evidence only. An old or unreachable broker must
// leave the operational view usable, with no inferred spending or authority.
func ObserveAttemptSpend(ctx context.Context, items []contracts.OperatorWork) {
	path, uid := controlEndpoint()
	observeAttemptSpend(ctx, path, uid, items)
}

func observeAttemptSpend(ctx context.Context, path string, uid uint32, items []contracts.OperatorWork) {
	var pins []string
	for i := range items {
		items[i].Spend = nil
		if pin := items[i].BuilderLaunchSHA256; pin != "" {
			pins = append(pins, pin)
		}
	}
	if path == "" || !contracts.ValidSpendQuery(pins) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, brokerRevokeWindow)
	defer cancel()
	body, err := json.Marshal(pins)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://broker.invalid/v1/control/attempt-spend", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	resp, err := controlTransport(path, uid).RoundTrip(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
		return
	}
	const limit = 8192
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var rows []contracts.AttemptSpend
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &rows) != nil || len(rows) > len(pins) {
		return
	}
	// Require the broker's complete wire shape. Missing amounts cannot become zero.
	encoded, err := json.Marshal(rows)
	if err != nil || !bytes.Equal(bytes.TrimSpace(raw), encoded) {
		return
	}
	byPin := map[string]*contracts.AttemptSpend{}
	for i := range rows {
		row := &rows[i]
		pin := row.LaunchSHA256
		if !slices.Contains(pins, pin) || !row.Matches(pin) || byPin[pin] != nil {
			return
		}
		byPin[pin] = row
	}
	for i := range items {
		items[i].Spend = byPin[items[i].BuilderLaunchSHA256]
	}
}
