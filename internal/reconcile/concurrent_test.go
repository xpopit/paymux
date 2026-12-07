package reconcile_test

import (
	"sync"
	"testing"

	"github.com/velixio/paymux/pkg/connector"
)

// Two reconcile runs applying the same settlement at the same time must not
// allocate its fees or its payout ledger entry twice: the single-winner guards
// on payment_attempts.settlement_id and settlements.payout_recorded decide the
// race, whichever order the transactions land in. The fees match the
// settlement's totals, so neither run may raise a discrepancy either.
func TestConcurrentReconcileRunsAllocateTheSettlementOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.capturedAttempt("pay_1", 50000)
		e.settlement(connector.SettlementSnapshot{ProviderSettlementID: "setl_race", Amount: 49100, Fees: 900, Tax: 100, Status: "processed",
			Items: []connector.SettlementItem{payLine("pay_1", 50000, 900, 100)}})

		const runs = 4
		var wg sync.WaitGroup
		errs := make(chan error, runs)
		for i := 0; i < runs; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := e.rec.RunAccount(ctx, e.acct)
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}

		if n := e.count("SELECT COUNT(*) FROM settlements"); n != 1 {
			t.Errorf("settlements = %d, want 1", n)
		}
		if n := e.count("SELECT COUNT(*) FROM ledger_entries WHERE kind = 'fee'"); n != 1 {
			t.Errorf("fee entries = %d, want 1", n)
		}
		if n := e.count("SELECT COUNT(*) FROM ledger_entries WHERE kind = 'fee_tax'"); n != 1 {
			t.Errorf("fee_tax entries = %d, want 1", n)
		}
		if n := e.count("SELECT COUNT(*) FROM ledger_entries WHERE kind = 'payout'"); n != 1 {
			t.Errorf("payout entries = %d, want 1", n)
		}
		// The provider's totals equal ours, so a run that saw the fees
		// unattached yet must not report a mismatch of its own.
		if n := e.count("SELECT COUNT(*) FROM recon_items"); n != 0 {
			t.Errorf("recon items = %d, want 0", n)
		}
		if kinds := e.alerts.kinds(); len(kinds) != 0 {
			t.Errorf("alerts = %v, want none", kinds)
		}
	})
}
