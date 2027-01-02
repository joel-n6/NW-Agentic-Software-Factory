package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Ask only for missing receipts. An automatic summary, or the request itself,
// is never a substitute for either clean receipt.
const codeRequest = "@codex review"
const securityRequest = "@codex security review"

func missingRequests(events []hostedEvent, head string) ([]string, error) {
	code, security := false, false
	for _, event := range events {
		if event.Event != "commented" {
			continue
		}
		if event.Body == codeRequest {
			code = true
		}
		if event.Body == securityRequest {
			security = true
		}
		if event.User.ID != connectorBot {
			continue
		}
		if event.App.ID != connectorApp {
			return nil, hostedHold("unexpected review producer")
		}
		if short, _ := codeReceiptRevision(event.Body); short != "" && strings.HasPrefix(head, short) {
			code = true
		}
		for _, prefix := range []string{receiptMarker, autoReceiptMarker} {
			if body, ok := strings.CutPrefix(event.Body, prefix); ok {
				if m := cleanReceipt.FindStringSubmatch(body); m != nil && strings.HasPrefix(head, m[1]) {
					security = true
				}
			}
		}
	}
	var requests []string
	if !code {
		requests = append(requests, codeRequest)
	}
	if !security {
		requests = append(requests, securityRequest)
	}
	return requests, nil
}

// A code request can itself start a security review. Give that review time
// to settle before considering a second comment. This selects a request
// only. The independent merge verifier still requires both receipts.
func (a DelegatedTarget) nextRequest(events []hostedEvent) (body string, done bool, err error) {
	missing, err := missingRequests(events, a.Pull.Head)
	if err != nil || len(missing) == 0 {
		return "", err == nil, err
	}
	var summary *hostedEvent
	var code *hostedEvent
	for i := range events {
		e := &events[i]
		if e.Event != "commented" || e.User.ID != connectorBot {
			continue
		}
		if strings.HasPrefix(e.Body, summaryMarker) {
			if summary != nil {
				return "", false, hostedHold("multiple review summaries")
			}
			summary = e
		}
		if short, _ := codeReceiptRevision(e.Body); short != "" && strings.HasPrefix(a.Pull.Head, short) {
			code = e
		}
	}
	if summary != nil {
		lines := strings.SplitN(summary.Body, "\n", 3)
		var state struct {
			Code     reviewState `json:"code_review"`
			Security reviewState `json:"security_review"`
		}
		if len(lines) < 2 || lines[0] != summaryMarker || strings.Count(summary.Body, "<!-- codex-review-state:") != 1 || !parseSummaryLine(lines[1], "codex-review-state", &state) {
			return "", false, hostedHold("invalid review state")
		}
		// A security-only installation can have no code state until we ask.
		// Never infer code completion from the absence of that state.
		if state.Code == (reviewState{}) {
			if missing[0] != codeRequest || state.Security == (reviewState{}) {
				return "", false, nil
			}
		} else if !cleanCodeSummary(summary.Body, a.Pull.Head) {
			return "", false, nil
		}
		full := a.Repository.Owner + "/" + a.Repository.Name
		if (state.Security != (reviewState{}) || strings.Contains(summary.Body, "<!-- codex-security-review:")) && !matchesSummary(summary.Body, full, a.Pull, "completed") {
			return "", false, nil
		}
	}
	if missing[0] == codeRequest {
		return codeRequest, false, nil
	}
	// A prior comment is enough to suppress a duplicate but never enough
	// to infer completion. Ignore stale summaries observed before the receipt.
	if code == nil || summary == nil || summary.Updated.Before(code.Created) {
		return "", false, nil
	}
	return securityRequest, false, nil
}

// Poll within the controller's original deadline. Wait one full poll
// between seeing an eligible request and sending it. Never retry a write
// when a request disappears from a subsequent timeline read.
func scheduleRequests(ctx context.Context, poll time.Duration, inspect func() (string, bool, error), send func(string) error) error {
	var previous string
	sentCode := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		body, done, err := inspect()
		if err != nil || done {
			return err
		}
		if body != "" && body == previous && !(sentCode && body == codeRequest) {
			if err := ctx.Err(); err != nil {
				return err
			}
			switch err := send(body); err {
			case errReviewMoved:
				body = "" // No reservation or write. Require two fresh observations.
			case nil:
				if body == securityRequest {
					return nil
				}
				sentCode = true
			default:
				return err
			}
		}
		previous = body
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

var errReviewMoved = errors.New("review request eligibility changed")

func (t TrialPublisher) readReviewRequest(ctx context.Context, p *probe) (string, bool, error) {
	if err := t.Guard(ctx); err != nil {
		return "", false, err
	}
	path := fmt.Sprintf("%s/issues/%d/timeline?per_page=100", t.root(), t.Target.Pull.PullNumber)
	var events []hostedEvent
	h, why := p.get(ctx, path, &events)
	if why != "" || len(h.Values("Link")) != 0 || len(events) >= 100 {
		return "", false, hostedHold("review request history unavailable")
	}
	return t.Target.nextRequest(events)
}

// RequestTrialReviews runs once after acceptance, under the signed trial
// grant. Never replay an ambiguous comment write or source text from an issue.
func (t TrialPublisher) RequestTrialReviews(ctx context.Context) error {
	a := t.Target
	if a.Pull.Validate() != nil || !(a.Journey == nil && a.Branch == TrialBase || a.journeyReady()) {
		return hostedHold("missing exact trial pull")
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	path := fmt.Sprintf("/issues/%d", a.Pull.PullNumber)
	if _, err := t.preflight(ctx, p); err != nil {
		return err
	}
	return scheduleRequests(ctx, time.Minute, func() (string, bool, error) {
		return t.readReviewRequest(ctx, p)
	}, func(body string) error {
		var ack hostedEvent
		if err := t.write(ctx, p, "pull_requests", http.MethodPost, path+"/comments", map[string]string{"body": body}, http.StatusCreated, &ack); err != nil {
			return err
		}
		if ack.ID == 0 || ack.User.ID != a.PublisherBotID || ack.User.Type != "Bot" || ack.App.ID != t.Installation.AppID || ack.Body != body || ack.Created.IsZero() || !ack.Created.Equal(ack.Updated) || ack.URL != fmt.Sprintf("https://github.com/%s/%s/pull/%d#issuecomment-%d", a.Repository.Owner, a.Repository.Name, a.Pull.PullNumber, ack.ID) {
			return hostedHold("trial review request unconfirmed")
		}
		return nil
	})
}
