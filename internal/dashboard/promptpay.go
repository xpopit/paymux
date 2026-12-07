package dashboard

import (
	"errors"
	"io"
	"net/http"

	"github.com/velixio/paymux/internal/store"
	"github.com/velixio/paymux/internal/thaipay"
	"github.com/velixio/paymux/pkg/connector"
	"github.com/velixio/paymux/pkg/connector/money"
)

type promptPayReview struct {
	AttemptID string
	Matches   []thaipay.Evidence
}

func (d *Dashboard) promptPaySubmit(w http.ResponseWriter, r *http.Request, s *session, upload bool) {
	p, ok := d.reviewedPayment(w, r, s)
	if !ok {
		return
	}
	if d.o.ThaiPay == nil || p.Currency != "THB" || p.Mode != "test" {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	a, err := d.o.Core.GetAttempt(ctx, r.PostForm.Get("attempt"))
	if errors.Is(err, store.ErrNotFound) || err == nil && a.PaymentID != p.ID {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		d.fail(w, err)
		return
	}
	notice := "Simulated transfer recorded. Check the test payment status above."
	if upload {
		file, _, readErr := r.FormFile("slip")
		if readErr != nil {
			err = thaipay.ErrSlip
		} else {
			defer file.Close()
			data, readErr := io.ReadAll(io.LimitReader(file, thaipay.MaxSlipBytes+1))
			if readErr != nil {
				err = thaipay.ErrSlip
			} else {
				err = d.o.ThaiPay.UploadSlip(ctx, a, p.Amount, data)
			}
		}
		notice = "Slip read. Compare the evidence with the bank statement before confirming."
	} else {
		amount, parseErr := money.ParseDecimal(r.PostForm.Get("amount"), "THB")
		if parseErr != nil {
			err = thaipay.ErrInvalid
		} else {
			err = d.o.ThaiPay.Verify(ctx, s.auditActor(), p, a, amount, r.PostForm.Get("reference"), r.PostForm.Get("evidence"))
		}
	}
	switch {
	case err == nil:
		d.renderPayment(w, r, s, http.StatusOK, "", notice)
	case errors.Is(err, thaipay.ErrConflict):
		d.renderPayment(w, r, s, http.StatusConflict, err.Error(), "")
	case errors.Is(err, thaipay.ErrInvalid), errors.Is(err, thaipay.ErrSlip),
		errors.Is(err, thaipay.ErrEvidence), errors.Is(err, thaipay.ErrOCR):
		d.renderPayment(w, r, s, http.StatusUnprocessableEntity, err.Error(), "")
	case errors.Is(err, connector.ErrNotFound):
		http.NotFound(w, r)
	default:
		d.fail(w, err)
	}
}
