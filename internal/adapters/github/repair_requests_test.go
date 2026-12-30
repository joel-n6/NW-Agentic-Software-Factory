package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRepairRequestSelection(t *testing.T) {
	event, summary, security, commit, code := hostedTestEvents(t)
	var a DelegatedTarget
	a.Repository.Owner, a.Repository.Name = "fixture", "example"
	a.Pull.Base, a.Pull.Head, a.Pull.PullNumber = baseSHA, headSHA, 3
	a.PublisherBotID = 99
	pub := TrialPublisher{Target: a, Installation: AppInstallationTarget{AppID: 37}}
	fields := fmt.Sprintf(`"code_review":{"commit_sha":%q,"status":"completed","has_any_findings":false,"has_unresolved_findings":false},`, headSHA)
	summary.Body = strings.Replace(summary.Body, `"security_review":`, fields+`"security_review":`, 1)
	running := summary
	running.Body = strings.ReplaceAll(summary.Body, "completed", "running")
	c, s := event(37, codeRequest), event(38, securityRequest)
	for _, v := range []*hostedEvent{&c, &s} {
		v.App.ID = 37
		v.User.ID = 99
	}
	for _, tc := range []struct {
		name       string
		comments   []hostedEvent
		op         string
		done, hold bool
	}{
		{"both missing", nil, "request-code", false, false},
		{"security only", []hostedEvent{security}, "request-code", false, false},
		{"waiting", []hostedEvent{c}, "", false, false},
		{"automatic running", []hostedEvent{running}, "", false, false},
		{"code complete", []hostedEvent{code, summary}, "request-security", false, false},
		{"lost code response", []hostedEvent{c, code, summary}, "request-security", false, false},
		{"both requested", []hostedEvent{c, s}, "", true, false},
		{"both automatic", []hostedEvent{summary, code, security}, "", true, false},
		{"wrong author", []hostedEvent{event(55, codeRequest)}, "", false, true},
		{"duplicate", []hostedEvent{c, c}, "", false, true},
		{"security without code", []hostedEvent{s}, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := []readyEvent{{hostedEvent: commit}, {hostedEvent: hostedEvent{ID: 50, Event: "ready_for_review", Created: observedTime}, Actor: appAccount{ID: 99, Type: "Bot"}}}
			for _, v := range tc.comments {
				events = append(events, readyEvent{hostedEvent: v})
			}
			proof, err := pub.readyHistory(events, headSHA, TrialWriteIntent{Operation: "ready", Head: headSHA, PullNumber: 3}, observedTime.Add(-time.Minute), observedTime)
			var got RepairRequestStatus
			if err == nil {
				got, err = pub.selectRepairRequest(repairHistory{proof, events})
			}
			if (err != nil) != tc.hold || got.Done != tc.done || got.Next.Operation != tc.op {
				t.Fatal(got, err)
			}
			if tc.op != "" {
				raw, err := repairComment(tc.op)
				if err != nil || got.Next.Head != headSHA || got.Next.PullNumber != 3 || got.Next.RequestSHA256 != contracts.SHA256([]byte(raw)) {
					t.Fatal(got, err)
				}
			}
		})
	}
}

func TestRepairRequestDispatch(t *testing.T) {
	event, _, _, _, _ := hostedTestEvents(t)
	for _, name := range []string{"code", "security", "automatic arrived", "different head", "quota", "reserved", "expired", "revoked", "lost reply", "wrong actor", "changed body", "edited", "other PR", "tamper", "unknown"} {
		t.Run(name, func(t *testing.T) {
			var pub TrialPublisher
			pub.Target.Repository.Owner, pub.Target.Repository.Name = "fixture", "example"
			pub.Target.Pull.PullNumber = 3
			pub.Target.PublisherBotID, pub.Installation.AppID = 99, 37
			op, body := "request-code", codeRequest
			if name == "security" {
				op, body = "request-security", securityRequest
			}
			raw := fmt.Sprintf(`{"body":%q}`, body)
			want := RepairRequestStatus{Next: TrialWriteIntent{Head: headSHA, Operation: op, RequestSHA256: contracts.SHA256([]byte(raw))}}
			if name == "tamper" {
				want.Next.RequestSHA256 = contracts.SHA256([]byte("other"))
			}
			if name == "unknown" {
				want.Next.Operation = "other"
			}
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writes.Add(1)
				data, err := io.ReadAll(r.Body)
				if err != nil || string(data) != raw || r.Method != "POST" || r.URL.Path != testRepo+"/issues/3/comments" {
					t.Error("unexpected request")
				}
				ack := event(12, body)
				ack.User.ID, ack.App.ID = 99, 37
				switch name {
				case "lost reply":
					panic(http.ErrAbortHandler)
				case "wrong actor":
					ack.User.ID++
				case "changed body":
					ack.Body = "other"
				case "edited":
					ack.Updated = ack.Created.Add(time.Second)
				case "other PR":
					ack.URL += "0"
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(ack)
			}))
			defer server.Close()
			api := &appScopeHTTP{client: server.Client(), origin: server.URL, version: apiVersion, now: time.Now}
			hold := errors.New("held")
			reservations := 0
			pub.Reserve = func(i TrialWriteIntent) error {
				reservations++
				if i != want.Next || name == "reserved" {
					return hold
				}
				return nil
			}
			pub.Guard = func(context.Context) error {
				if name == "revoked" {
					return hold
				}
				return nil
			}
			inspect := func(context.Context) (RepairRequestStatus, error) {
				v := want
				switch name {
				case "automatic arrived":
					v.Done = true
					v.Next = TrialWriteIntent{}
				case "different head":
					v.Next.Head = baseSHA
				case "quota":
					return RepairRequestStatus{}, hold
				}
				return v, nil
			}
			expires := time.Now().Add(time.Minute)
			if name == "expired" {
				expires = time.Now().Add(-time.Second)
			}
			err := pub.sendConfirmedRequest(t.Context(), want, inspect, expires, func(raw string) error { return pub.dispatchRepairComment(t.Context(), api, "fixture", raw) })
			if (err == nil) != (name == "code" || name == "security") {
				t.Fatal(err)
			}
			expected, posts := 1, int32(1)
			switch name {
			case "automatic arrived", "different head", "quota", "tamper", "unknown":
				expected, posts = 0, 0
			case "reserved", "expired", "revoked":
				posts = 0
			}
			if reservations != expected || writes.Load() != posts {
				t.Fatal(reservations, writes.Load(), err)
			}
		})
	}
}
