package control

import (
	"encoding/json/v2"
	"errors"
	"maps"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	journeyFile     = "tests/test_review_journey.py"
	journeyCriteria = "975a3027bce28a493c4b147dbd1699045ed772afc51e5827ec7e8fa775b75feb"
	journeyImage    = "python@sha256:d1f53c761efb83cc3c238a8ee02e85384c7482f2b282fcbc817e5a38e3d55cd7"
	journeyModel    = "gpt-6.3-astra"
)

func journeyPins() map[string]string {
	return map[string]string{
		journeyFile:                       "00edeb18439a5adc23ad7ed51be4d25127956cd7e2c23256cffab9c9a74d8763",
		"scripts/check-review-journey.py": "5d71920f4423d719377b060db56c180fe75622d4e92adc13128e85d4bf06594b",
		"docs/review-journey.json":        "41f1a80a127092f87bf2f93c7bd1908be380d3b19170d26591ba0f4f8eb5395d",
	}
}

type journeyClaim struct {
	Enrollment string            `json:"enrollment"`
	Criteria   string            `json:"criteria"`
	Inputs     map[string]string `json:"inputs"`
	Model      string            `json:"model"`
	Billing    string            `json:"billing"`
	Started    time.Time         `json:"started"`
}
type journeyCandidate struct {
	Claim   string `json:"claim"`
	File    string `json:"file"`
	Content string `json:"content"`
}
type journeyReplay struct {
	File     string `json:"file"`
	Digest   string `json:"sha256"`
	Original string `json:"original"`
	Mutation string `json:"duplicate_guard_removed"`
	Image    string `json:"image"`
}
type journeyResult struct {
	Claim     string        `json:"claim"`
	Candidate string        `json:"candidate"`
	State     string        `json:"state"`
	Replay    journeyReplay `json:"replay"`
	Finished  time.Time     `json:"finished"`
}

// The enrollment digest and window come from the controller's durable admission.
// A consistent worker report supplies untrusted input for independent replay.
// It cannot authorize publication, acceptance or a retry.
func restoreJourneyProposal(enrollment string, issued, expires, now time.Time, claim, candidate, result []byte) ([]byte, error) {
	hold := errors.New("journey proposal evidence unavailable or inconsistent")
	if !contracts.IsDigest(enrollment) || issued.IsZero() || !expires.After(issued) || expires.Sub(issued) > 24*time.Hour || !now.Before(expires) || len(claim) > 4096 || len(candidate) > 16384 || len(result) > 4096 {
		return nil, hold
	}
	var c journeyClaim
	var p journeyCandidate
	var r journeyResult
	strict := json.RejectUnknownMembers(true)
	if json.Unmarshal(claim, &c, strict) != nil || json.Unmarshal(candidate, &p, strict) != nil || json.Unmarshal(result, &r, strict) != nil {
		return nil, hold
	}
	if c.Enrollment != enrollment || c.Criteria != journeyCriteria || !maps.Equal(c.Inputs, journeyPins()) || c.Model != journeyModel || c.Billing != "chatgpt-subscription" || c.Started.Before(issued) || r.Finished.Before(c.Started) || r.Finished.After(now) {
		return nil, hold
	}
	content := []byte(p.Content)
	if len(content) == 0 || p.File != journeyFile || p.Claim != contracts.SHA256(claim) || r.Claim != p.Claim || r.Candidate != contracts.SHA256(candidate) || r.State != "verified_local_proposal" || r.Replay != (journeyReplay{journeyFile, contracts.SHA256(content), "pass", "assertion_failed", journeyImage}) {
		return nil, hold
	}
	return content, nil
}
