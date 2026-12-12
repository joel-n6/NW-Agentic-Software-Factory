package control

import (
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestPreparedProviderSelectionPreservesRepositoryAndRevision(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	a := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo-a", SourceID: "native"}
	b := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo-b", SourceID: "native"}
	config := providerconfig.Empty()
	config.Connections = []providerconfig.Connection{
		{ID: "a-first", RouteID: providerconfig.SyntheticRoute, Enabled: true},
		{ID: "a-next", RouteID: providerconfig.SyntheticRoute, Enabled: true},
		{ID: "b-only", RouteID: providerconfig.SyntheticRoute, Enabled: true},
		{ID: "broker", RouteID: providerconfig.BrokerRoute, CredentialRef: providerconfig.BrokerKeyRef, Enabled: true},
	}
	config.Repositories = []providerconfig.Repository{
		{Scope: a, Allowed: []string{"a-first", "a-next", "broker"}, Selection: "a-first"},
		{Scope: b, Allowed: []string{"b-only"}, Selection: "b-only"},
	}
	first, err := providerconfig.Save(t.Context(), root, "", config)
	if err != nil {
		t.Fatal(err)
	}
	worker := lima.WorkerConfig{PublicTaskGateway: true}
	old, err := prepareProviderSelection(root, a, worker)
	if err != nil {
		t.Fatal(err)
	}
	config.Repositories[0].Selection = "a-next"
	second, err := providerconfig.Save(t.Context(), root, first.Revision, config)
	if err != nil {
		t.Fatal(err)
	}
	newA, errA := prepareProviderSelection(root, a, worker)
	newB, errB := prepareProviderSelection(root, b, worker)
	if errA != nil || errB != nil {
		t.Fatalf("prepare: %v, %v", errA, errB)
	}
	if old.ConnectionID != "a-first" || old.Revision != first.Revision ||
		newA.ConnectionID != "a-next" || newA.Revision != second.Revision || newB.ConnectionID != "b-only" ||
		!matchesProviderSelection(old, worker) {
		t.Fatal("route preparations mixed scopes or rewrote the earlier pin")
	}
	config.Connections[1].Enabled = false
	third, err := providerconfig.Save(t.Context(), root, second.Revision, config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepareProviderSelection(root, a, worker); err == nil {
		t.Fatal("new launch accepted a disabled provider")
	}
	config.Repositories[0].Selection = "broker"
	funded, err := providerconfig.Save(t.Context(), root, third.Revision, config)
	if err != nil {
		t.Fatal(err)
	}
	brokerWorker := lima.WorkerConfig{
		CredentialBroker: true, FundedPublicTaskGateway: true, PublicTaskModel: contracts.PublicTaskLunaModel,
		NativeProfileSHA256: lima.FundedPublicTaskNativeProfileSHA256(),
	}
	brokerPin, err := prepareProviderSelection(root, a, brokerWorker)
	if err != nil || brokerPin == nil || *brokerPin != (contracts.ProviderSelection{
		ConnectionID: "broker", RouteID: providerconfig.BrokerRoute, Revision: funded.Revision,
	}) {
		t.Fatalf("funded profile did not pin the saved broker route: %v, %v", brokerPin, err)
	}
	if _, err := prepareProviderSelection(root, b, brokerWorker); err == nil {
		t.Fatal("worker accepted a broker selection from another repository")
	}
	unbrokered := brokerWorker
	unbrokered.CredentialBroker = false
	wrongProfile := brokerWorker
	wrongProfile.NativeProfileSHA256 = lima.PublicTaskNativeProfileFor(contracts.PublicTaskLunaModel)
	for _, cfg := range []lima.WorkerConfig{worker, unbrokered, wrongProfile} {
		if _, err := prepareProviderSelection(root, a, cfg); err == nil {
			t.Fatal("broker selection admitted a worker without the exact broker transport and profile")
		}
	}
}
