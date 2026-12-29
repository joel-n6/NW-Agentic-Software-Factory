package contracts

import (
	"encoding/json"
	"fmt"
)

// TrialReferences are read-only navigation hints. They never substitute for
// a review receipt or a live gate. Keep numeric GitHub IDs exact in browsers.
type TrialReferences struct {
	Repository  PublicGitHubRepository `json:"repository"`
	Application uint64                 `json:"application,string"`
	Code        uint64                 `json:"code,string"`
	Security    uint64                 `json:"security,string"`
	Checks      [7]string              `json:"checks"`
}

func (r TrialReferences) Valid() bool {
	if r.Repository.Validate() != nil || r.Application == 0 || r.Code == 0 || r.Security == 0 || r.Code == r.Security {
		return false
	}
	seen := map[string]bool{}
	for i, id := range r.Checks {
		if i >= 4 && id == "" {
			continue
		}
		if !validRunID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func validRunID(id string) bool {
	var n uint64
	return len(id) <= 20 && json.Unmarshal([]byte(id), &n) == nil && n > 0 && fmt.Sprint(n) == id
}

// TrialCIHold can describe a blocked observation only. It cannot carry
// review evidence, a successful check or a disposition.
type TrialCIHold struct {
	Repository PublicGitHubRepository `json:"repository"`
	Checks     [4]string              `json:"checks"`
	Outcomes   [4]string              `json:"outcomes"`
}

func (h TrialCIHold) Valid() bool {
	if h.Repository.Validate() != nil {
		return false
	}
	seen := map[string]bool{}
	for i, id := range h.Checks {
		outcome := h.Outcomes[i]
		if outcome == "" && id == "" {
			continue
		}
		if (outcome != "failed" && outcome != "skipped") || !validRunID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return len(seen) > 0
}
