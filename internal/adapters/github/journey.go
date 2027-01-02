package github

import (
	"regexp"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// No issue text, filename or directory preference can select this route.
func (t DelegatedTarget) journeyReady() bool {
	return t.Journey.Active(time.Now()) && t.Repair == nil && contracts.JourneyRepository(t.Repository) &&
		t.Issue == contracts.JourneyIssue && t.Criteria == contracts.JourneyCriteria && t.Branch == contracts.JourneyBase &&
		t.Strategy == "merge" && t.Directory == "tests" && t.Submitter.ID == 197001358 && t.Submitter.Login == "joel-n6"
}

func (t DelegatedTarget) trialFile() string {
	if t.Journey != nil {
		return contracts.JourneyFile
	}
	return TrialFile
}

func journeyFiles(dir string, count int, files []delegatedFile) bool {
	if dir != "tests" || count != 1 || len(files) != 1 {
		return false
	}
	f := files[0]
	return f.Name == contracts.JourneyFile && f.Status == "modified" && f.Previous == "" && f.Patch != "" && f.Changes > 0 && f.Changes <= 100
}

// Independently restrict the append to the pinned method setup and calls over
// local lists. The model supplies the assertions. Never execute them here.
const journeyPrefixLength = 221
const journeyPrefixHash = "2beb1fc10d80ef1cc042c1746666f271bc408598ad263cad8b56ee46bb8e3f10"

var journeyTokens = regexp.MustCompile(`(cases|events|verify|self[.]assertRaises|ValueError|with |[0-9]|[ ,:\[\]()+-])`)

func validJourneyAppend(before, after string) bool {
	suffix, ok := strings.CutPrefix(after, before)
	if !ok || contracts.SHA256([]byte(before)) != contracts.JourneyBefore || len(suffix) <= journeyPrefixLength || len(suffix) > journeyPrefixLength+2048 || contracts.SHA256([]byte(suffix[:journeyPrefixLength])) != journeyPrefixHash {
		return false
	}
	return journeyAssertions(suffix[journeyPrefixLength:])
}

func journeyAssertions(body string) bool {
	if !strings.HasSuffix(body, "\n") {
		return false
	}
	control, assertion, inside := false, false, false
	for _, line := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
		if !strings.HasPrefix(line, "        ") || journeyTokens.ReplaceAllString(line, "") != "" {
			return false
		}
		switch {
		case inside:
			if !strings.HasPrefix(line, "            verify(") || !strings.HasSuffix(line, ")") {
				return false
			}
			inside = false
		case line == "        verify(cases, events)":
			control = true
		case line == "        with self.assertRaises(ValueError):":
			inside = true
			assertion = true
		case strings.HasPrefix(line, "        self.assertRaises(ValueError, verify, ") && strings.HasSuffix(line, ")"):
			assertion = true
		default:
			return false
		}
	}
	return control && assertion && !inside
}

// The observer computes this from the actual head blob. The controller
// compares it with the bytes from the independently retained worker result.
func JourneyReport(pull contracts.ReviewPullIdentity, content string) (string, error) {
	return contracts.Digest(struct {
		Verifier, Criteria, Content string
		Pull                        contracts.ReviewPullIdentity
	}{"journey-append-v1", contracts.JourneyCriteria, contracts.SHA256([]byte(content)), pull})
}
