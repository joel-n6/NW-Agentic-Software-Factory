package control

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// Preparation pins the current selection. Admission rechecks it before a new
// worker reservation. The broker still requires its own spending grant.
func prepareProviderSelection(path string, scope contracts.Scope, config lima.WorkerConfig) (*contracts.ProviderSelection, error) {
	if path == "" {
		return nil, nil
	}
	settings, err := providerconfig.Load(path)
	if err != nil {
		return nil, contracts.Reject(contracts.CodeConflict, "provider settings could not be verified")
	}
	connection, err := settings.Selected(scope)
	if err != nil {
		return nil, contracts.Reject(contracts.CodeConflict, "this repository has no enabled selected provider connection")
	}
	selection := &contracts.ProviderSelection{
		ConnectionID: connection.ID,
		RouteID:      connection.RouteID,
		Revision:     settings.Revision,
	}
	if !matchesProviderSelection(selection, config) {
		return nil, contracts.Reject(contracts.CodeConflict, "the selected provider route is not qualified for this enrolled worker")
	}
	return selection, nil
}

func matchesProviderSelection(selection *contracts.ProviderSelection, worker lima.WorkerConfig) bool {
	if selection == nil || worker.SyntheticGateway || worker.ReviewedGateway {
		return false
	}
	switch selection.RouteID {
	case providerconfig.SyntheticRoute:
		return worker.PublicTaskGateway && !worker.FundedPublicTaskGateway && !worker.CredentialBroker &&
			worker.PublicTaskModel == ""
	case providerconfig.BrokerRoute:
		return worker.FundedPublicTaskGateway && !worker.PublicTaskGateway && worker.CredentialBroker &&
			worker.PublicTaskModel == contracts.PublicTaskLunaModel &&
			worker.NativeProfileSHA256 == lima.FundedPublicTaskNativeProfileSHA256()
	default:
		return false
	}
}

func delegatedCorrection(call contracts.DeliveryCall) bool {
	return call.DraftRepair != nil && call.DraftRepair.Service != (contracts.DraftRepairServiceDecision{})
}

// The signed settings revision belongs only to a service correction.
// Owner plans keep their existing per-repository selection checks.
func matchesRepairSelection(call contracts.DeliveryCall, pin *contracts.ProviderSelection) bool {
	if !delegatedCorrection(call) {
		return true
	}
	return call.Attempt == 2 && pin != nil && pin.RouteID == providerconfig.SyntheticRoute &&
		contracts.IsDigest(pin.Revision) && pin.Revision == call.DraftRepair.Service.SettingsRevision
}

func (n clampNative) reservationGuard(call contracts.DeliveryCall, selection *contracts.ProviderSelection) func(context.Context, contracts.LaunchRequest, func() error) error {
	if selection == nil && !delegatedCorrection(call) {
		return nil
	}
	return func(ctx context.Context, request contracts.LaunchRequest, reserve func() error) error {
		if selection == nil || request.Provider == nil || *request.Provider != *selection ||
			request.Ref.Scope != call.Scope || !matchesRepairSelection(call, request.Provider) {
			return providerconfig.ErrDenied
		}
		if delegatedCorrection(call) {
			return providerconfig.GuardDelegatedRepair(ctx, n.providerSettings, call.Scope, *request.Provider, call.DraftRepair.Service.SettingsRevision, reserve)
		}
		return providerconfig.GuardAttempt(ctx, n.providerSettings, call.Scope, *request.Provider, call.Attempt, reserve)
	}
}
