package contracts

import "time"

// JourneyGrant is an opt-in for a single public subscription experiment.
// Admission pins a private worker manifest, never a provider credential.
type JourneyGrant struct {
	Epoch     string    `json:"epoch"`
	Issued    time.Time `json:"issued_at"`
	Expires   time.Time `json:"expires_at"`
	Operator  uint32    `json:"operator_uid"`
	Admission string    `json:"admission_sha256"`
}

const (
	JourneyBase     = "joel/unattended-156-integration"
	JourneyFile     = "tests/test_review_journey.py"
	JourneyCriteria = "975a3027bce28a493c4b147dbd1699045ed772afc51e5827ec7e8fa775b75feb"
	JourneyBefore   = "00edeb18439a5adc23ad7ed51be4d25127956cd7e2c23256cffab9c9a74d8763"
	JourneyIssue    = 156
)

func (g *JourneyGrant) Active(now time.Time) bool {
	return g != nil && g.Operator != 0 && IsDigest(g.Admission) && g.Issued.Nanosecond() == 0 && g.Expires.Nanosecond() == 0 && ValidateEpoch(g.Epoch, g.Issued, g.Expires, now.UTC()) == nil
}

func JourneyRepository(repo PublicGitHubRepository) bool {
	return repo.Validate() == nil && repo.ID == 1493571361 && repo.Owner == "joel-n6" && repo.Name == "NW-Agentic-Software-Factory"
}
