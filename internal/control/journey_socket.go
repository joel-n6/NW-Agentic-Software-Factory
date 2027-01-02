package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

var errJourney = errors.New("subscription dispatch held")

type journeyRecords struct {
	Claim     []byte `json:"claim"`
	Candidate []byte `json:"candidate"`
	Result    []byte `json:"result"`
}

// The desktop can send only a manifest and evidence. Authority and the
// durable one-shot claim stay with the pre-login service.
func collectJourney(conn net.Conn, g contracts.JourneyGrant, base string, guard func() error, record func(string, any) error, now func() time.Time) (string, error) {
	r := bufio.NewReaderSize(conn, 48<<10)
	read := func() []byte {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return nil
		}
		return line[:len(line)-1]
	}
	send := func(s string) bool {
		if !g.Active(now()) || guard() != nil || !g.Active(now()) {
			return false
		}
		_, err := fmt.Fprintln(conn, s)
		return err == nil
	}
	raw := read()
	if contracts.SHA256(raw) != g.Admission || !manifestMatches(raw, g, base) {
		return "", errJourney
	}
	if record("worker-admission", bytes.Clone(raw)) != nil || !send("dispatch "+g.Admission) {
		return "", errJourney
	}
	for range 128 {
		line := read()
		if bytes.Equal(line, []byte("guard "+g.Admission)) {
			if !send("continue") {
				return "", errJourney
			}
			continue
		}
		var records journeyRecords
		if json.Unmarshal(line, &records, json.RejectUnknownMembers(true)) != nil || record("worker-evidence", records) != nil || guard() != nil || !g.Active(now()) {
			return "", errJourney
		}
		proposal, e := restoreJourneyProposal(g.Admission, g.Issued, g.Expires, now(), records.Claim, records.Candidate, records.Result)
		if e != nil {
			return "", e
		}
		return string(proposal), nil
	}
	return "", errJourney
}

func manifestMatches(raw []byte, g contracts.JourneyGrant, base string) bool {
	// The policy editor pins all bytes including paths, boot and worker scripts.
	var m struct {
		Version, Issue, Attempts                                              int
		UID                                                                   uint32
		Base, Branch, Repository, Target, Provider, Criteria, Model, Revision string
		Issued, Expires                                                       time.Time
	}
	return json.Unmarshal(raw, &m, json.MatchCaseInsensitiveNames(true)) == nil &&
		m.Version == 1 && m.Issue == contracts.JourneyIssue && m.Attempts == 1 &&
		m.UID == g.Operator && m.Base == base && m.Branch == contracts.JourneyBase &&
		m.Repository == "joel-n6/NW-Agentic-Software-Factory" && m.Target == journeyFile &&
		m.Provider == "chatgpt-subscription" && m.Criteria == journeyCriteria && m.Model == journeyModel &&
		m.Revision == g.Epoch && m.Issued.Equal(g.Issued) && m.Expires.Equal(g.Expires)
}

func (j trialJournal) journeyWorker(ctx context.Context, g contracts.JourneyGrant, base string, guard, preflight func(context.Context) error) (string, error) {
	if g.Operator == uint32(os.Geteuid()) || os.Geteuid() == 0 {
		return "", errJourney
	}
	ctx, cancel := context.WithDeadline(ctx, g.Expires)
	defer cancel()
	dial := net.Dialer{Timeout: 5 * time.Second}
	for {
		if !g.Active(time.Now()) || guard(ctx) != nil {
			return "", errJourney
		}
		c, e := dial.DialContext(ctx, "unix", "/private/var/run/nwaf-journey/worker.sock")
		if e == nil {
			defer c.Close()
			peer, err := operator.ReadPeerUID(c)
			deadline, _ := ctx.Deadline()
			if err != nil || peer != g.Operator || c.SetDeadline(deadline) != nil || preflight(ctx) != nil {
				return "", errJourney
			}
			stop := context.AfterFunc(ctx, func() { c.Close() })
			defer stop()
			return collectJourney(c, g, base, func() error { return guard(ctx) }, j.record, time.Now)
		}
		// No request has been delivered. Wait for the desktop without retrying
		// a connection after any part of dispatch may have been observed.
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}
