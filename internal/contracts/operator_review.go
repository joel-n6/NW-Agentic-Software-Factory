package contracts

import (
	"strings"
	"unicode/utf8"
)

// OperatorReview carries the decision and its supporting review notes only
// across the owner socket. Workflow and worker messages receive the digest.
type OperatorReview struct {
	Decision DeliveryDecision `json:"decision"`
	Findings string           `json:"findings,omitempty"`
}

func (r OperatorReview) Validate() error {
	if err := r.Decision.Validate(); err != nil {
		return err
	}
	if r.Findings == "" && r.Decision.Action == DeliveryRepair && r.Decision.FindingsSHA256 == "" {
		return nil
	}
	if !validOperatorNotes(r.Findings) || r.Decision.FindingsSHA256 != SHA256([]byte(r.Findings)) {
		return Reject(CodeInvalid, "review notes differ from the decision digest")
	}
	return nil
}

func validOperatorNotes(text string) bool {
	return len(text) <= 4096 && utf8.ValidString(text) && strings.TrimSpace(text) != "" &&
		strings.IndexFunc(text, func(c rune) bool { return c < 32 && c != '\t' && c != '\n' || c == 127 }) < 0
}
