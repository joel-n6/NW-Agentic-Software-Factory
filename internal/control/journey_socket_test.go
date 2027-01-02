package control

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"net"
	"strings"
	"testing"
	"time"
)

func TestJourneyExchange(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	digest := contracts.SHA256
	for _, name := range []string{"ok", "disconnected", "revoked", "stale", "unrecorded", "expired", "lost-result"} {
		t.Run(name, func(t *testing.T) {
			encode := func(v any) []byte {
				b, e := json.Marshal(v)
				if e != nil {
					t.Fatal(e)
				}
				return b
			}
			g := contracts.JourneyGrant{Issued: now.Add(-time.Minute), Expires: now.Add(time.Hour), Epoch: "experiment", Operator: 501}
			base := digest([]byte("base"))
			raw := encode(map[string]any{"version": 1, "issue": 156, "uid": 501, "base": base, "branch": contracts.JourneyBase, "target": journeyFile,
				"criteria": journeyCriteria, "model": journeyModel, "provider": "chatgpt-subscription", "attempts": 1, "issued": g.Issued, "expires": g.Expires,
				"revision": g.Epoch, "repository": "joel-n6/NW-Agentic-Software-Factory"})
			g.Admission = digest(raw)
			claim := encode(journeyClaim{g.Admission, journeyCriteria, journeyPins(), journeyModel, "chatgpt-subscription", now})
			text := "fixture"
			candidate := encode(journeyCandidate{digest(claim), journeyFile, text})
			result := encode(journeyResult{digest(claim), digest(candidate), "verified_local_proposal", journeyReplay{journeyFile, digest([]byte(text)), "pass", "assertion_failed", journeyImage}, now})
			records := encode(journeyRecords{claim, candidate, result})
			left, right := net.Pipe()
			defer left.Close()
			defer right.Close()
			left.SetDeadline(time.Now().Add(3 * time.Second))
			right.SetDeadline(time.Now().Add(3 * time.Second))
			if name == "stale" {
				base = digest([]byte("other"))
			}
			done := make(chan bool, 1)
			go func() {
				defer right.Close()
				fmt.Fprintln(right, string(raw))
				r := bufio.NewReader(right)
				s, _ := r.ReadString('\n')
				if name == "disconnected" || s != "dispatch "+g.Admission+"\n" {
					done <- false
					return
				}
				fmt.Fprintln(right, "guard "+g.Admission)
				s, _ = r.ReadString('\n')
				if s != "continue\n" {
					done <- false
					return
				}
				if name != "lost-result" {
					fmt.Fprintln(right, string(records))
				}
				done <- true
			}()
			var keys []string
			calls := 0
			guard := func() error {
				calls++
				if name == "revoked" && calls > 1 {
					return errJourney
				}
				return nil
			}
			record := func(k string, v any) error {
				keys = append(keys, k)
				if name == "unrecorded" {
					return errJourney
				}
				return nil
			}
			clock := func() time.Time {
				if name == "expired" {
					return g.Expires
				}
				return now
			}
			got, e := collectJourney(left, g, base, guard, record, clock)
			left.Close()
			allowed := <-done
			if name == "ok" {
				if got != text || e != nil || !allowed || strings.Join(keys, ",") != "worker-admission,worker-evidence" {
					t.Fatal(got, e, keys)
				}
			} else if e == nil || got != "" || allowed != (name == "lost-result") {
				t.Fatal("incorrect outcome", e, allowed)
			}
		})
	}
}
