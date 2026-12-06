package lima

import (
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// WorkerConfig is the trusted local operator configuration shared by the
// standalone diagnostic and the managed deterministic worker.
type WorkerConfig struct {
	SchemaVersion           int                       `json:"schema_version"`
	StateRoot               string                    `json:"state_root"`
	LimaPath                string                    `json:"lima_path"`
	LimaHome                string                    `json:"lima_home"`
	Instance                string                    `json:"instance"`
	NativeProfileSHA256     string                    `json:"native_profile_sha256,omitempty"`
	SyntheticGateway        bool                      `json:"synthetic_gateway,omitempty"`
	ReviewedGateway         bool                      `json:"reviewed_gateway,omitempty"`
	PublicTaskModel         string                    `json:"public_task_model,omitempty"`
	PublicTaskGateway       bool                      `json:"public_task_gateway,omitempty"`
	FundedPublicTaskGateway bool                      `json:"funded_public_task_gateway,omitempty"`
	CredentialBroker        bool                      `json:"credential_broker,omitempty"`
	ClaudeFixture           bool                      `json:"claude_fixture,omitempty"`
	ClaudeReviewer          bool                      `json:"claude_reviewer,omitempty"`
	CapacitySHA256          string                    `json:"capacity_sha256,omitempty"`
	PythonCheck             *contracts.PythonCLICheck `json:"python_check,omitempty"`
}

func (c WorkerConfig) Validate() error {
	if c.SchemaVersion != contracts.Version || !filepath.IsAbs(c.StateRoot) ||
		!filepath.IsAbs(c.LimaPath) || !filepath.IsAbs(c.LimaHome) || c.Instance == "" {
		return contracts.Reject(contracts.CodeInvalid, "worker config requires version 1, absolute paths, and an instance")
	}
	if !gatewayModesValid(c.SyntheticGateway, c.ReviewedGateway, c.PublicTaskGateway, c.FundedPublicTaskGateway) {
		return contracts.Reject(contracts.CodeInvalid, "select exactly one native gateway mode")
	}
	if !publicTaskModelValid(c.PublicTaskGateway, c.FundedPublicTaskGateway, c.PublicTaskModel) {
		return contracts.Reject(contracts.CodeInvalid, "public task model differs from its selected gateway")
	}
	if c.CredentialBroker && !c.ReviewedGateway && !c.FundedPublicTaskGateway {
		return contracts.Reject(contracts.CodeInvalid, "credential broker requires reviewed or funded Responses mode")
	}
	if err := c.Runner().validateClaudeProfile(); err != nil {
		return err
	}
	if c.CapacitySHA256 != "" && !contracts.IsDigest(c.CapacitySHA256) {
		return contracts.Reject(contracts.CodeInvalid, "worker capacity requires an exact SHA-256 pin")
	}
	if c.PythonCheck != nil {
		if c.NativeProfileSHA256 != "" || c.SyntheticGateway || c.ReviewedGateway || c.PublicTaskGateway || c.FundedPublicTaskGateway {
			return contracts.Reject(contracts.CodeInvalid, "Python CLI check requires a dedicated credential-free runner")
		}
		if _, err := c.PythonCheck.Digest(); err != nil {
			return err
		}
	}
	return SeparateStateRoots(c.StateRoot, c.LimaHome)
}

func (c WorkerConfig) Runner() *Runner {
	return &Runner{LimaPath: c.LimaPath, LimaHome: c.LimaHome, Instance: c.Instance,
		NativeProfileSHA256: c.NativeProfileSHA256, SyntheticGateway: c.SyntheticGateway, ReviewedGateway: c.ReviewedGateway,
		PublicTaskGateway: c.PublicTaskGateway, FundedPublicTaskGateway: c.FundedPublicTaskGateway, PublicTaskModel: c.PublicTaskModel,
		CredentialBroker: c.CredentialBroker,
		ClaudeFixture:    c.ClaudeFixture, ClaudeReviewer: c.ClaudeReviewer, PythonCheck: c.PythonCheck}
}

func SeparateStateRoots(state, limaHome string) error {
	for _, path := range []*string{&state, &limaHome} {
		if canonical, err := filepath.EvalSymlinks(*path); err == nil {
			*path = canonical
		}
	}
	for _, pair := range [][2]string{{state, limaHome}, {limaHome, state}} {
		rel, err := filepath.Rel(pair[0], pair[1])
		if err == nil && filepath.IsLocal(rel) {
			return contracts.Reject(contracts.CodeInvalid, "host journal must be separate from other runtime or target directories")
		}
	}
	return nil
}

func gatewayModesValid(synthetic, reviewed, task, funded bool) bool {
	return !(synthetic && (reviewed || task || funded) || reviewed && (task || funded) || task && funded)
}
