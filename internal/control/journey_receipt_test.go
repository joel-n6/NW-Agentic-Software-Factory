package control

import (
	"bytes"
	"encoding/json/v2"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRestoreJourneyProposal(t *testing.T) {
	issued := time.Date(2027, 1, 2, 1, 0, 0, 0, time.UTC)
	expires := issued.Add(24 * time.Hour)
	now := issued.Add(time.Minute)
	grant := contracts.SHA256([]byte("admission"))
	encode := func(v any) []byte {
		t.Helper()
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	// Opaque bytes here must still undergo the independent source and replay checks.
	content := "fixture only"
	for _, tc := range []string{"complete", "crossed", "expired", "oversized-window", "late", "different-input", "api", "changed-candidate", "lost-result", "uncertain", "mutation-missed", "duplicate", "extra", "clock-reversed", "wrong-file", "stale-claim"} {
		t.Run(tc, func(t *testing.T) {
			end, at := expires, now
			c := journeyClaim{grant, journeyCriteria, journeyPins(), journeyModel, "chatgpt-subscription", issued}
			switch tc {
			case "crossed":
				c.Enrollment = contracts.SHA256([]byte("other"))
			case "expired":
				at = end
			case "oversized-window":
				end = end.Add(time.Second)
			case "different-input":
				delete(c.Inputs, journeyFile)
			case "api":
				c.Billing = "api"
			case "clock-reversed":
				c.Started = now
			}
			claim := encode(c)
			if tc == "duplicate" {
				claim = append([]byte(`{"billing":"chatgpt-subscription",`), claim[1:]...)
			}
			p := journeyCandidate{contracts.SHA256(claim), journeyFile, content}
			if tc == "wrong-file" {
				p.File = "tests/other.py"
			}
			candidate := encode(p)
			r := journeyResult{p.Claim, contracts.SHA256(candidate), "verified_local_proposal", journeyReplay{journeyFile, contracts.SHA256([]byte(content)), "pass", "assertion_failed", journeyImage}, issued.Add(time.Second)}
			switch tc {
			case "late":
				r.Finished = now.Add(time.Second)
			case "changed-candidate":
				candidate = append(candidate, ' ')
			case "uncertain":
				r.State = "held"
			case "mutation-missed":
				r.Replay.Mutation = "pass"
			case "stale-claim":
				claim = append(claim, ' ')
			}
			result := encode(r)
			if tc == "lost-result" {
				result = nil
			}
			if tc == "extra" {
				result = append([]byte(`{"approved":true,`), result[1:]...)
			}
			got, err := restoreJourneyProposal(grant, issued, end, at, claim, candidate, result)
			if tc == "complete" {
				if err != nil || !bytes.Equal(got, []byte(content)) {
					t.Fatal(err)
				}
				return
			}
			if err == nil || got != nil {
				t.Fatal("accepted inconsistent evidence")
			}
		})
	}
}
