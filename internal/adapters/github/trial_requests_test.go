package github

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTrialReviewOrder(t *testing.T) {
	event, summary, security, _, code := hostedTestEvents(t)
	var target DelegatedTarget
	target.Repository.Owner, target.Repository.Name = "fixture", "example"
	target.Pull.PullNumber, target.Pull.Head = 3, headSHA
	fields := fmt.Sprintf(`"code_review":{"commit_sha":%q,"status":"completed","has_any_findings":false,"has_unresolved_findings":false},`, headSHA)
	summary.Body = strings.Replace(summary.Body, `"security_review":`, fields+`"security_review":`, 1)
	running := summary
	running.Body = strings.ReplaceAll(summary.Body, `"status":"completed"`, `"status":"running"`)
	securityRunning := running
	securityRunning.Body = strings.Replace(running.Body, `"status":"running"`, `"status":"completed"`, 1)
	stale := summary
	stale.Updated = code.Created.Add(-time.Second)
	drift := summary
	drift.Body = strings.ReplaceAll(summary.Body, headSHA, baseSHA)
	wrong := summary
	wrong.App.ID++
	codeRequested := event(35, codeRequest)
	codeRequested.User.ID = 77
	automatic := security
	automatic.Body = strings.Replace(security.Body, receiptMarker, autoReceiptMarker, 1)
	for _, tc := range []struct {
		name  string
		polls [][]hostedEvent
		want  []string
		hold  bool
	}{
		{"one request triggers both", [][]hostedEvent{{running}, {summary}, {summary}, {summary}, {summary}, {codeRequested, summary}, {running, code}, {securityRunning, code}, {securityRunning, code}, {summary, code, automatic}}, []string{codeRequest}, false},
		{"missing security after fresh completion", [][]hostedEvent{{summary}, {summary}, {codeRequested, summary}, {codeRequested, summary}, {stale, code}, {stale, code}, {summary, code}, {summary, code}}, []string{codeRequest, securityRequest}, false},
		{"late automatic receipt", [][]hostedEvent{{summary, code}, {summary, code, automatic}}, nil, false},
		{"running and stale summaries reset eligibility", [][]hostedEvent{{summary, code}, {securityRunning, code}, {summary, code}, {drift, code}, {drift, code}, {summary, code}, {summary, code, security}}, nil, false},
		{"no summary then observed requests", [][]hostedEvent{nil, nil, {codeRequested}, {codeRequested}, {summary, code, event(9, securityRequest)}}, []string{codeRequest}, false},
		{"already requested", [][]hostedEvent{{codeRequested, event(9, securityRequest)}}, nil, false},
		{"duplicate summaries", [][]hostedEvent{{summary, summary}}, nil, true},
		{"wrong producer", [][]hostedEvent{{summary}, {wrong}}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			i := 0
			err := scheduleRequests(t.Context(), 0, func() (string, bool, error) {
				if i >= len(tc.polls) {
					t.Fatal("unexpected extra poll")
				}
				i++
				return target.nextRequest(tc.polls[i-1])
			}, func(body string) error {
				got = append(got, body)
				if body == securityRequest && i != len(tc.polls) {
					t.Fatal("security requested before code settled")
				}
				return nil
			})
			if (err != nil) != tc.hold || i != len(tc.polls) || !slices.Equal(got, tc.want) {
				t.Fatalf("poll %d requests %v error %v", i, got, err)
			}
		})
	}
}

func TestTrialReviewScheduleStops(t *testing.T) {
	for _, mode := range []string{"revoked", "lost reply", "canceled before write", "canceled while waiting"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls, writes := 0, 0
			failure := errors.New("hold")
			delay := time.Duration(0)
			if mode == "canceled while waiting" {
				delay = time.Hour
			}
			err := scheduleRequests(ctx, delay, func() (string, bool, error) {
				calls++
				if calls > 2 {
					t.Fatal("retried after stop")
				}
				if calls == 2 && mode == "revoked" {
					return "", false, failure
				}
				if calls == 2 && mode == "canceled before write" || mode == "canceled while waiting" {
					cancel()
				}
				return codeRequest, false, nil
			}, func(string) error { writes++; return failure })
			if mode == "lost reply" {
				if writes != 1 || err != failure {
					t.Fatal("did not hold on ambiguous write")
				}
			} else if writes != 0 || err == nil {
				t.Fatal("unexpected write after stop")
			}
		})
	}
}

func TestReviewChangedBeforeReservation(t *testing.T) {
	calls, attempts := 0, 0
	err := scheduleRequests(t.Context(), 0, func() (string, bool, error) {
		calls++
		if calls > 4 {
			t.Fatal("did not settle")
		}
		return securityRequest, false, nil
	}, func(body string) error {
		attempts++
		if calls != attempts*2 || body != securityRequest {
			t.Fatal("did not wait for two fresh observations")
		}
		if attempts == 1 {
			return errReviewMoved
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatal(err, attempts)
	}
}

func TestTrialReviewTimeline(t *testing.T) {
	b := readerFixture()
	var pub TrialPublisher
	pub.Target.Repository = b.Repository
	pub.Target.Pull.PullNumber = 73
	pub.Target.Pull.Head = headSHA
	pub.Guard = func(context.Context) error { return nil }
	_, _, security, _, code := hostedTestEvents(t)
	path := pub.root() + "/issues/73/timeline?per_page=100"
	requests := trialRequests{routes: map[string]any{path: []hostedEvent{}}}
	pipe := &readPipe{send: &requests, recv: bufio.NewReader(&requests.replies), output: io.NopCloser(&requests.replies)}
	ctx := context.WithValue(t.Context(), reviewReadKey{}, reviewReader{root: pub.root(), service: pipe})
	p := &probe{origin: apiOrigin}
	if body, done, err := pub.readReviewRequest(ctx, p); err != nil || done || body != codeRequest {
		t.Fatal(body, done, err)
	}
	requests.routes[path] = []hostedEvent{code, security}
	if body, done, err := pub.readReviewRequest(ctx, p); err != nil || !done || body != "" {
		t.Fatal(body, done, err)
	}
	requests.routes[path] = make([]hostedEvent, 100)
	if _, _, err := pub.readReviewRequest(ctx, p); err == nil {
		t.Fatal("accepted a potentially truncated timeline")
	}
	pub.Guard = func(context.Context) error { return context.Canceled }
	if _, _, err := pub.readReviewRequest(ctx, p); err != context.Canceled || requests.reads != 3 {
		t.Fatal("read after revocation", requests.reads, err)
	}
}

func TestReviewOnlyOneAutomaticRole(t *testing.T) {
	_, securityOnly, security, _, code := hostedTestEvents(t)
	var target DelegatedTarget
	target.Repository.Owner, target.Repository.Name = "fixture", "example"
	target.Pull.PullNumber, target.Pull.Head = 3, headSHA
	codeOnly := securityOnly
	codeOnly.Body = fmt.Sprintf(summaryMarker+"\n"+`<!-- codex-review-state:v1 {"code_review":{"commit_sha":%q,"status":"completed","has_any_findings":false,"has_unresolved_findings":false}} -->`, headSHA)
	pending := codeOnly
	pending.Body = strings.Replace(codeOnly.Body, "completed", "running", 1)
	emptyCode := securityOnly
	emptyCode.Body = strings.Replace(securityOnly.Body, `"security_review":`, `"code_review":{"commit_sha":null,"status":null},"security_review":`, 1)
	runningSecurity := securityOnly
	runningSecurity.Body = strings.ReplaceAll(securityOnly.Body, "completed", "running")
	for _, tc := range []struct {
		name   string
		events []hostedEvent
		want   string
	}{
		{"security only", []hostedEvent{securityOnly, security}, codeRequest},
		{"security with empty code", []hostedEvent{emptyCode, security}, codeRequest},
		{"security without receipt", []hostedEvent{securityOnly}, codeRequest},
		{"code only", []hostedEvent{codeOnly, code}, securityRequest},
		{"code active", []hostedEvent{pending}, ""},
		{"security active", []hostedEvent{runningSecurity}, ""},
		{"code receipt without completion", []hostedEvent{securityOnly, code}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, done, err := target.nextRequest(tc.events)
			if got != tc.want || done || err != nil {
				t.Fatalf("want %q got %q done=%v err=%v", tc.want, got, done, err)
			}
		})
	}
}
