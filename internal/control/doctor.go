package control

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// InstalledReadiness reports what the local and namespace checks observed.
type InstalledReadiness struct {
	SchemaVersion           int             `json:"schema_version"`
	InstallationID          string          `json:"installation_id"`
	FactorySHA256           string          `json:"factory_sha256"`
	FactoryDSHA256          string          `json:"factoryd_sha256"`
	ReleaseGenerationSHA256 string          `json:"generation_sha256,omitempty"`
	DaemonProtocol          string          `json:"daemon_protocol"`
	RegistryIntegrity       string          `json:"registry_integrity"`
	Ownership               string          `json:"ownership"`
	Scope                   contracts.Scope `json:"scope"`
	BaseRevision            string          `json:"base_revision"`
	TemporalNamespace       string          `json:"temporal_namespace"`
	NamespaceID             string          `json:"namespace_id"`
	RetentionSeconds        int64           `json:"retention_seconds"`
}

// DoctorInstalled inspects the configured enrollment and its installation.
// It neither opens an admission controller nor initializes an enrollment.
func DoctorInstalled(ctx context.Context, e contracts.Enrollment, i *Installation) (InstalledReadiness, error) {
	var result InstalledReadiness
	if i == nil {
		return result, contracts.Reject(contracts.CodeInvalid, "doctor requires the installed factory command")
	}
	if err := e.Validate(time.Now()); err != nil {
		return result, err
	}
	if err := ValidateForInstallation(ctx, e, i); err != nil {
		return result, err
	}
	factory, daemon, err := i.doctorRelease(ctx)
	if err != nil {
		return result, err
	}
	temporal, err := dialTemporal(ctx, e)
	if err != nil {
		return result, err
	}
	defer temporal.Close()
	namespace, err := describeNamespace(ctx, temporal, e.Namespace)
	if err != nil {
		return result, err
	}
	want, err := i.measureOwner(ctx, e, namespace.id)
	if err != nil {
		return result, err
	}
	ownership := "unclaimed"
	err = i.withRegistry(ctx, func(_ *os.Root, _ *os.File, r ownershipRegistry) error {
		matched, err := r.matchesOwner(want)
		if err != nil {
			return err
		}
		if matched {
			ownership = "matching-claim"
		} else if len(r.Owners) >= maxClaims {
			return contracts.Reject(contracts.CodeCapacity, "installation has no free repository owner slots")
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	return InstalledReadiness{
		SchemaVersion: contracts.Version, InstallationID: i.ID,
		FactorySHA256: factory, FactoryDSHA256: daemon, DaemonProtocol: DaemonInstallationProtocol,
		ReleaseGenerationSHA256: i.ReleaseGenerationSHA256,
		RegistryIntegrity:       "verified", Ownership: ownership, Scope: e.Scope, BaseRevision: e.BaseRevision,
		TemporalNamespace: e.Namespace, NamespaceID: namespace.id, RetentionSeconds: int64(namespace.retention / time.Second),
	}, nil
}

func (i *Installation) doctorRelease(ctx context.Context) (string, string, error) {
	if i.ReleaseGenerationSHA256 != "" {
		active, err := ReadRelease(ctx, i.root)
		if err != nil {
			return "", "", err
		}
		if active.InstallationID != i.ID || active.GenerationSHA256 != i.ReleaseGenerationSHA256 {
			return "", "", releaseUnavailable()
		}
		return active.FactorySHA256, active.FactoryDSHA256, nil
	}
	factory, err := i.verifyAlias("factory")
	if err != nil {
		return "", "", err
	}
	if factory != i.activeSHA256 {
		return "", "", unavailableOwnership()
	}
	daemon, err := i.verifyAlias("factoryd")
	return factory, daemon, err
}

func (i *Installation) verifyAlias(program string) (string, error) {
	bin := filepath.Join(i.root, "bin")
	info, err := os.Lstat(bin)
	if err != nil || !info.IsDir() || !ownedMode(info, 0o700) {
		return "", unavailableOwnership()
	}
	target, err := os.Readlink(filepath.Join(bin, program))
	prefix := program + "-" + i.ID + "-"
	digest, ok := strings.CutPrefix(target, prefix)
	if err != nil || !ok || !contracts.IsDigest(digest) {
		return "", unavailableOwnership()
	}
	if err := checkPinnedBinary(filepath.Join(bin, target), program == "factoryd", digest); err != nil {
		return "", err
	}
	return digest, nil
}
