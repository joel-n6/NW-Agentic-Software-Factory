package broker

import "testing"

func TestPromptOutcomeNeedsMatchingBrokerReadback(t *testing.T) {
	for _, row := range []struct{ done, status, want string }{
		{"ready", "keychain-readable", "ready"},
		{"ready", "keychain-unavailable", "unconfirmed"},
		{"ready", "broker-unreachable", "unconfirmed"},
		{"removed", "keychain-unavailable", "removed"},
		{"removed", "keychain-readable", "unconfirmed"},
		{"removed", "broker-unreachable", "unconfirmed"},
		{"removed", "probe-busy", "unconfirmed"},
	} {
		if got := confirmPrompt(row.done, row.status); got != row.want {
			t.Errorf("%s after %s: got %s, want %s", row.done, row.status, got, row.want)
		}
	}
}
