package brokerpolicy

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestWorkerFenceRequiresRecentRunningEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		grant, _, _, worker := prepareGrant(t, 1, "heartbeat", nil)
		worker.Start(t)
		reservations := 0
		admit := func() error {
			return grant.Worker.WithBrokerDispatch(t.Context(), grant.WorkerUID, grant.Launch, grant.WorkerProfileSHA256, grant.Quote.ExpiresAt, nil, nil, func() error {
				reservations++
				return nil
			})
		}
		time.Sleep(31 * time.Second)
		if err := admit(); err == nil || reservations != 0 {
			t.Fatal("a stale running receipt admitted spending")
		}
		if _, err := worker.Service.Observe(t.Context(), grant.Launch); err != nil {
			t.Fatal(err)
		}
		if err := admit(); err != nil || reservations != 1 {
			t.Fatal("fresh running evidence should allow admission", err)
		}
	})
}
