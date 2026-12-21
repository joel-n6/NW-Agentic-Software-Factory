package github

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type mergeRulesetDetail struct {
	ID          uint64            `json:"id"`
	Source      string            `json:"source"`
	SourceType  string            `json:"source_type"`
	Target      string            `json:"target"`
	Enforcement string            `json:"enforcement"`
	UpdatedAt   time.Time         `json:"updated_at"`
	Bypass      *[]jsontext.Value `json:"bypass_actors"`
}

type readMergeOwnerAPI func(context.Context, string, any) bool

func mergeOwnerCLI(ctx context.Context, version, contributor string) (readMergeOwnerAPI, error) {
	if reader, ok := ctx.Value(reviewReadKey{}).(reviewReader); ok {
		if reader.service != nil || reader.binary == "" {
			return nil, contracts.Reject(contracts.CodeInvalid, "merge owner reads require a native CLI")
		}
		return func(ctx context.Context, path string, out any) bool {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			_, why := reviewOutput(ctx, reader.ownerCommand(ctx, path, version, contributor), out)
			return why == ""
		}, nil
	}
	executable, err := exec.LookPath("gh")
	if err != nil || !filepath.IsAbs(executable) {
		return nil, contracts.Reject(contracts.CodeInvalid, "a trusted GitHub CLI is required on PATH to verify owner-only merge requirements")
	}
	return func(ctx context.Context, path string, out any) bool {
		cmd := exec.CommandContext(ctx, executable, "api", "--hostname", "github.com", "--method", "GET",
			"-H", "X-GitHub-Api-Version: "+version, "-H", "Cache-Control: no-cache", path)
		cmd.WaitDelay = time.Second
		stdout, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return false
		}
		raw, readErr := io.ReadAll(io.LimitReader(stdout, maxBody+1))
		if readErr != nil || len(raw) > maxBody {
			_ = cmd.Process.Kill()
		}
		if cmd.Wait() != nil || readErr != nil || len(raw) > maxBody {
			return false
		}
		return json.Unmarshal(raw, out) == nil
	}, nil
}

func observeMergeBypass(ctx context.Context, read readMergeOwnerAPI, root string, rules []mergeProtectionRule, now func() time.Time) string {
	const unknown = "bypass_inventory_unconfirmed"
	if len(rules) == 0 {
		return unknown
	}
	type source struct{ name, kind string }
	provenance := make(map[uint64]source)
	for _, rule := range rules {
		if rule.RulesetID == 0 || rule.Source == "" || rule.SourceType == "" {
			return unknown
		}
		incoming := source{rule.Source, rule.SourceType}
		if existing, ok := provenance[rule.RulesetID]; ok && incoming != existing {
			return unknown
		}
		provenance[rule.RulesetID] = incoming
	}
	ids := make([]uint64, 0, len(provenance))
	for id := range provenance {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	seen := make(map[uint64]time.Time, len(ids))
	for pass := range 2 {
		for _, id := range ids {
			path := root + "/rulesets/" + strconv.FormatUint(id, 10) + "?includes_parents=true"
			var detail mergeRulesetDetail
			from := provenance[id]
			if !read(ctx, path, &detail) || detail.ID != id || !strings.EqualFold(detail.Source, from.name) ||
				detail.SourceType != from.kind || detail.Target != "branch" || detail.Enforcement != "active" ||
				detail.UpdatedAt.IsZero() || detail.UpdatedAt.After(now()) || detail.Bypass == nil {
				return unknown
			}
			if pass == 1 && !detail.UpdatedAt.Equal(seen[id]) {
				return "bypass_inventory_changed_during_readback"
			}
			if len(*detail.Bypass) != 0 {
				return "bypass_actors_present"
			}
			seen[id] = detail.UpdatedAt
		}
	}
	return "no_bypass_actors_observed"
}
