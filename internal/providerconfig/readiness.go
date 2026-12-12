package providerconfig

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/broker"
)

// Readiness is a local observation, separate from the reviewed route's
// qualification and the controller's per-launch spending authority.
type Readiness struct {
	ConnectionID string    `json:"connection_id"`
	Revision     string    `json:"revision"`
	LocalStatus  string    `json:"local_status"`
	CheckedAt    time.Time `json:"checked_at"`
}

func Check(ctx context.Context, path, revision, id string) (Readiness, error) {
	state, err := Load(path)
	if err != nil {
		return Readiness{}, err
	}
	if state.Revision != revision {
		return Readiness{}, ErrConflict
	}
	for _, entry := range state.Config.Connections {
		if entry.ID != id {
			continue
		}
		status := "disabled"
		if entry.Enabled {
			switch entry.RouteID {
			case SyntheticRoute:
				status = "fixture-no-credential"
			case BrokerRoute:
				status = broker.CredentialStatus(ctx)
			}
		}
		return Readiness{ConnectionID: id, Revision: revision, LocalStatus: status, CheckedAt: time.Now().UTC()}, nil
	}
	return Readiness{}, ErrDenied
}
