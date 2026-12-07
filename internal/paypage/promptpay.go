package paypage

import (
	"net/http"
	"net/url"
	"time"

	"github.com/velixio/paymux/connectors/promptpay"
	"github.com/velixio/paymux/internal/qrcode"
	"github.com/velixio/paymux/internal/web"
	"github.com/velixio/paymux/pkg/connector/money"
)

func (h *Handler) RegisterPromptPay(m Mux) {
	m.HandleFunc("GET /promptpay/{ref}", withLook(h.promptPayPage))
}

func (h *Handler) promptPayPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ref, account := r.PathValue("ref"), r.URL.Query().Get("pa")
	live, err := h.o.Flow.LiveConnector(ctx, account)
	if err != nil {
		h.notFound(w)
		return
	}
	c, ok := live.Connector.(promptpay.Controller)
	if !ok {
		h.notFound(w)
		return
	}
	order, err := c.State(ctx, ref)
	if err != nil {
		h.notFound(w)
		return
	}
	ret := "/return/" + url.PathEscape(account) + "/" + url.PathEscape(ref)
	if order.PaymentID != "" {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, ret, http.StatusSeeOther)
		return
	}
	amount, _ := money.FormatDecimal(order.Amount, "THB")
	v := &web.PromptPayPage{Amount: amount, ReturnURL: ret, Expired: time.Now().UnixMilli() >= order.ExpiresAt}
	if !v.Expired {
		qr, err := qrcode.New(order.QR)
		if err != nil {
			h.serverError(w, "", err)
			return
		}
		v.QRPath, v.QRBox = qr.Path(), qr.ViewBox()
	}
	h.page(w, http.StatusOK, "promptpay_checkout", web.PayPage{PromptPay: v})
}
