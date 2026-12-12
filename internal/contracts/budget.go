package contracts

// BudgetLimits are additional ceilings, never grants. Monetary fields use
// integer cents. A zero ceiling pauses new paid work at that scope.
type BudgetLimits struct {
	Monthly int64 `json:"monthly_cents"`
	Daily   int64 `json:"daily_cents"`
	Task    int64 `json:"task_cents"`
	Repairs int   `json:"repairs"`
	Warning int   `json:"warning_percent"`
}

func (b BudgetLimits) Valid() bool {
	return b.Monthly >= 0 && b.Monthly <= 100000000 && b.Daily >= 0 && b.Daily <= 100000000 && b.Task >= 0 && b.Task <= 100000000 && b.Repairs >= 0 && b.Repairs <= 1 && b.Warning >= 1 && b.Warning <= 100
}

type BudgetPolicy struct {
	Installation BudgetLimits            `json:"installation"`
	Providers    map[string]BudgetLimits `json:"providers"`
	Repositories []RepositoryBudget      `json:"repositories"`
}

type RepositoryBudget struct {
	Scope  Scope        `json:"scope"`
	Limits BudgetLimits `json:"limits"`
}

func (b BudgetPolicy) Valid() bool {
	if !b.Installation.Valid() || b.Providers == nil || b.Repositories == nil || len(b.Repositories) > 64 {
		return false
	}
	for id, l := range b.Providers {
		switch id {
		case "openai", "anthropic", "google", "xai", "cursor":
		default:
			return false
		}
		if !l.Valid() {
			return false
		}
	}
	seen := map[Scope]bool{}
	for _, r := range b.Repositories {
		if r.Scope.Validate() != nil || seen[r.Scope] || !r.Limits.Valid() {
			return false
		}
		seen[r.Scope] = true
	}
	return true
}

func (b BudgetPolicy) Limits(provider string, scope Scope) []BudgetLimits {
	out := []BudgetLimits{b.Installation}
	if l, ok := b.Providers[provider]; ok {
		out = append(out, l)
	}
	for _, r := range b.Repositories {
		if r.Scope == scope {
			out = append(out, r.Limits)
		}
	}
	return out
}

type BudgetUsage struct {
	Month int64 `json:"month_micro_usd"`
	Day   int64 `json:"day_micro_usd"`
}

type BudgetReport struct {
	Revision     string            `json:"revision"`
	PolicySHA256 string            `json:"policy_sha256"`
	Lifetime     int64             `json:"lifetime_micro_usd"`
	Reserved     int64             `json:"reserved_micro_usd"`
	Installation BudgetUsage       `json:"installation"`
	Repositories []RepositoryUsage `json:"repositories"`
}

type RepositoryUsage struct {
	Scope Scope       `json:"scope"`
	Usage BudgetUsage `json:"usage"`
}

type BudgetChange struct {
	Revision string       `json:"revision"`
	Policy   BudgetPolicy `json:"policy"`
}
