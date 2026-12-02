package profiles

import (
	"context"

	resolved "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

// The config is a reviewed operator input. The separate context request can
// select sources only within the enrolled pins.
type FileConfig struct {
	SchemaVersion int             `json:"schema_version"`
	Context       resolved.Config `json:"context"`
	Profile       Request         `json:"profile"`
}

// CompileFiles compiles the reviewed config and scoped context selection used by
// both the interactive preparation command and the supervised fixture.
func CompileFiles(ctx context.Context, configPath, contextPath string) (Bundle, error) {
	var cfg FileConfig
	if err := jsoninput.Load(configPath, &cfg); err != nil {
		return Bundle{}, err
	}
	if cfg.SchemaVersion != Version {
		return Bundle{}, contracts.Reject(contracts.CodeInvalid, "unsupported profile configuration version")
	}
	var request resolved.Request
	if err := jsoninput.Load(contextPath, &request); err != nil {
		return Bundle{}, err
	}
	packet, err := resolved.Assemble(ctx, cfg.Context, request)
	if err != nil {
		return Bundle{}, err
	}
	cfg.Profile.SubjectRevision, err = resolved.VerifySubjectRevision(ctx, cfg.Context)
	if err != nil {
		return Bundle{}, err
	}
	bundle, err := Compile(cfg.Profile, packet)
	if err != nil {
		return Bundle{}, err
	}
	if err := ctx.Err(); err != nil {
		return Bundle{}, contracts.WithCause(contracts.CodeUnknown, "profile preparation deadline reached", err)
	}
	return bundle, nil
}

// Snapshot returns compiler-owned bytes after the staged artifact on disk has
// independently matched the freshly compiled result. No later read of mutable
// operator paths can change the bytes the worker transfers.
func Snapshot(root string, bundle Bundle) (Manifest, map[string]string, error) {
	m, err := Verify(root, bundle)
	if err != nil {
		return Manifest{}, nil, err
	}
	files := make(map[string]string, len(bundle.files))
	for _, f := range bundle.files {
		files[f.path] = f.content
	}
	return m, files, nil
}
