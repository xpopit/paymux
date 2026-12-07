package payouts_test

import (
	"strings"
	"testing"
	"time"

	"github.com/velixio/paymux/internal/jobs"
	"github.com/velixio/paymux/internal/store"
	"github.com/velixio/paymux/internal/store/storetest"
	"github.com/velixio/paymux/pkg/connector"
)

// A payout whose submit job was queued before a restart is submitted by the
// queue that comes up after it — the job row lives in the database, not in
// memory — exactly once, and then followed to its end like any other payout.
func TestPayoutSubmitSurvivesARestart(t *testing.T) {
	storetest.EachMigrated(t, func(t *testing.T, db *store.DB) {
		e := newEnv(t, db, []string{"payout"})
		p, err := e.create(nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(e.fake.PayoutCalls) != 0 {
			t.Fatal("the provider was called before the restart")
		}

		// The process restarts: a new queue over the same database, the
		// handlers registered again, the old queue discarded without running.
		q2 := jobs.New(db, jobs.Options{Clock: e.clock, Jitter: func() float64 { return 0 }})
		e.svc.RegisterJobs(q2)
		e.q = q2

		e.run()
		if len(e.fake.PayoutCalls) != 1 {
			t.Fatalf("provider calls after restart = %d, want 1", len(e.fake.PayoutCalls))
		}
		if got := e.get(p.ID); got.Status != "processing" {
			t.Fatalf("after restart = %+v", got)
		}

		// The provider completes it; the next poll books it.
		e.fake.Locked(func() {
			s := e.fake.Payouts[p.ProviderRef]
			s.Status, s.RawStatus, s.UTR = connector.PayoutSucceeded, "processed", "UTR1"
			e.fake.Payouts[p.ProviderRef] = s
		})
		e.advance(61 * time.Second)
		got := e.get(p.ID)
		if got.Status != "succeeded" || len(e.fake.PayoutCalls) != 1 {
			t.Fatalf("after poll = %+v provider calls = %d", got, len(e.fake.PayoutCalls))
		}
		want := []string{"payout.created", "payout.processing", "payout.succeeded"}
		if strings.Join(e.types(), ",") != strings.Join(want, ",") {
			t.Fatalf("events = %v", e.types())
		}
	})
}
