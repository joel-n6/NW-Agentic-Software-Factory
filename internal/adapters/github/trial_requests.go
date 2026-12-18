package github

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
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

// RequestTrialReviews runs once after acceptance, under the signed trial
// grant. Never replay an ambiguous comment write or source text from an issue.
func (t TrialPublisher) RequestTrialReviews(ctx context.Context) error {
	a := t.Target
	if a.Pull.Validate() != nil || a.Branch != TrialBase {
		return hostedHold("missing exact trial pull")
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	path := fmt.Sprintf("/issues/%d", a.Pull.PullNumber)
	for _, body := range []string{codeRequest, securityRequest} {
		if _, err := t.preflight(ctx, p); err != nil {
			return err
		}
		var events []hostedEvent
		h, why := p.get(ctx, t.root()+path+"/timeline?per_page=100", &events)
		if why != "" || len(h.Values("Link")) != 0 || len(events) >= 100 {
			return hostedHold("review request history unavailable")
		}
		missing, err := missingRequests(events, a.Pull.Head)
		if err != nil {
			return err
		}
		if !slices.Contains(missing, body) {
			continue
		}
		var ack hostedEvent
		if err := t.write(ctx, p, "pull_requests", http.MethodPost, path+"/comments", map[string]string{"body": body}, http.StatusCreated, &ack); err != nil {
			return err
		}
		if ack.ID == 0 || ack.User.ID != a.PublisherBotID || ack.User.Type != "Bot" || ack.App.ID != t.Installation.AppID || ack.Body != body || ack.Created.IsZero() || !ack.Created.Equal(ack.Updated) || ack.URL != fmt.Sprintf("https://github.com/%s/%s/pull/%d#issuecomment-%d", a.Repository.Owner, a.Repository.Name, a.Pull.PullNumber, ack.ID) {
			return hostedHold("trial review request unconfirmed")
		}
	}
	return nil
}
