package control

import (
	"errors"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDraftRepairGatewayBudget(t *testing.T) {
	const textLimit = 11 << 10
	const wireLimit = 28 << 10
	for _, tc := range []struct {
		name, task, correction string
		wantBudget             int
		wantJSON               bool
	}{
		{name: "exact decoded text with UTF-8", task: strings.Repeat("x", textLimit-2), correction: "é", wantBudget: -1},
		{name: "one byte over decoded text", task: strings.Repeat("x", textLimit-2), correction: "éx", wantBudget: 2},
		{name: "guest-sized prompt exceeds gateway budget", task: strings.Repeat("x", 10900), correction: strings.Repeat("y", 4096), wantBudget: 364},
		{name: "exact escaped wire size", task: strings.Repeat("<", (wireLimit-2)/6), correction: "xy", wantBudget: -1},
		{name: "one byte over escaped wire size", task: strings.Repeat("<", (wireLimit-2)/6), correction: "xyz", wantBudget: 2, wantJSON: true},
		{name: "wire budget leaves room for a shorter correction", task: strings.Repeat("<", (wireLimit-2)/6-1), correction: "<xyz", wantBudget: 8, wantJSON: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkDraftRepairGatewayBudget(tc.task+tc.correction, tc.correction)
			if tc.wantBudget < 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var bound *contracts.DraftRepairPromptLimitError
			if !errors.As(err, &bound) || !bound.Gateway || bound.JSONEncoded != tc.wantJSON || bound.CorrectionBytesAllowed != tc.wantBudget {
				t.Fatalf("expected safe correction budget %d, got %v", tc.wantBudget, err)
			}
		})
	}
}
