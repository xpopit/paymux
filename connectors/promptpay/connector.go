package promptpay

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/velixio/paymux/pkg/connector"
)

const Name = "promptpay"

var info = connector.Info{
	Name: Name, Version: "1", DisplayName: "Thai Payment · PromptPay", TestOnly: true, Currencies: []string{"THB"},
	Methods: []string{"bank_transfer"}, MinChargeMinor: map[string]int64{"THB": 1},
	ConfigSchema: json.RawMessage(`{
		"type": "object", "required": ["recipient_type", "recipient"], "additionalProperties": false,
		"properties": {
			"recipient_type": {"type":"string", "title":"Recipient type", "enum":["mobile","national_id","tax_id","wallet"]},
			"recipient": {"type":"string", "title":"PromptPay recipient", "x-secret":true},
			"device_token": {"type":"string", "title":"Android device token", "x-secret":true, "description":"A random secret of at least 32 characters."},
			"sms_sender": {"type":"string", "title":"Bank SMS sender"},
			"notification_package": {"type":"string", "title":"Bank Android package"}
		}
	}`),
}

type configuration struct {
	RecipientType       string `json:"recipient_type"`
	Recipient           string `json:"recipient"`
	DeviceToken         string `json:"device_token"`
	SMSSender           string `json:"sms_sender"`
	NotificationPackage string `json:"notification_package"`
}

type conn struct {
	cfg     configuration
	account string
	deps    connector.Deps
}

type Order struct {
	QR          string
	Amount      int64
	CreatedAt   int64
	ExpiresAt   int64
	ConfirmedAt int64
	PaymentID   string
}

type receipt struct {
	BankID string
	At     int64
}

type Controller interface {
	State(context.Context, string) (Order, error)
	AcceptDeviceEvent(token, source, sender string) bool
	Confirm(context.Context, string, int64, string, int64) error
}

func init() { connector.Register(Name, New, info) }

func New(raw json.RawMessage, deps connector.Deps) (connector.Connector, error) {
	var cfg configuration
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("%w: invalid PromptPay configuration", connector.ErrInvalidCredentials)
	}
	account, err := recipient(cfg.RecipientType, cfg.Recipient)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", connector.ErrInvalidCredentials, err)
	}
	if cfg.DeviceToken != "" && len(cfg.DeviceToken) < 32 {
		return nil, fmt.Errorf("%w: Android device token must contain at least 32 characters", connector.ErrInvalidCredentials)
	}
	return &conn{cfg: cfg, account: account, deps: deps}, nil
}

func (c *conn) Info() connector.Info { return info }

func (c *conn) TestConnection(context.Context) error { return nil }

func (c *conn) origin() (string, string) {
	if c.deps.URLs == nil {
		return "", ""
	}
	hook, err := url.Parse(c.deps.URLs.WebhookURL())
	if err != nil || hook.Host == "" {
		return "", ""
	}
	origin := hook.Scheme + "://" + hook.Host
	if checkout, ok := c.deps.URLs.(interface{ CheckoutOrigin() string }); ok && checkout.CheckoutOrigin() != "" {
		origin = strings.TrimRight(checkout.CheckoutOrigin(), "/")
	}
	return origin, path.Base(hook.Path)
}

func (c *conn) CheckoutHosts() connector.CheckoutHosts {
	origin, _ := c.origin()
	return connector.CheckoutHosts{Self: origin}
}

func (c *conn) State(ctx context.Context, ref string) (Order, error) {
	if c.deps.KV == nil || ref == "" {
		return Order{}, connector.ErrNotFound
	}
	raw, found, err := c.deps.KV.Get(ctx, "order:"+ref)
	if err != nil {
		return Order{}, err
	}
	if !found {
		return Order{}, connector.ErrNotFound
	}
	var order Order
	if err := json.Unmarshal(raw, &order); err != nil {
		return Order{}, err
	}
	confirmed, found, err := c.deps.KV.Get(ctx, "receipt:"+ref)
	if err != nil || !found {
		return order, err
	}
	var r receipt
	if err := json.Unmarshal(confirmed, &r); err != nil {
		return Order{}, err
	}
	order.PaymentID, order.ConfirmedAt = r.BankID, r.At
	return order, nil
}

func (c *conn) save(ctx context.Context, ref string, order Order) error {
	data, err := json.Marshal(order)
	if err != nil {
		return err
	}
	return c.deps.KV.Set(ctx, "order:"+ref, data, 0)
}

func (c *conn) CreateCheckout(ctx context.Context, req connector.CheckoutRequest) (connector.CheckoutResult, error) {
	if req.Currency != "THB" || req.ProviderRef == "" {
		return connector.CheckoutResult{}, fmt.Errorf("%w: PromptPay requires THB and a payment reference", connector.ErrRejected)
	}
	origin, account := c.origin()
	if origin == "" || c.deps.KV == nil {
		return connector.CheckoutResult{}, errors.New("PromptPay checkout requires Paymux URLs and storage")
	}
	order, err := c.State(ctx, req.ProviderRef)
	if errors.Is(err, connector.ErrNotFound) {
		code, qrErr := payload(c.account, req.Amount)
		if qrErr != nil {
			return connector.CheckoutResult{}, fmt.Errorf("%w: %s", connector.ErrRejected, qrErr)
		}
		now := c.deps.Now()
		order = Order{QR: code, Amount: req.Amount, CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(15 * time.Minute).UnixMilli()}
		err = c.save(ctx, req.ProviderRef, order)
	}
	if err != nil {
		return connector.CheckoutResult{}, err
	}
	if order.Amount != req.Amount {
		return connector.CheckoutResult{}, fmt.Errorf("%w: checkout reference already has another amount", connector.ErrRejected)
	}
	page := origin + "/promptpay/" + url.PathEscape(req.ProviderRef) + "?pa=" + url.QueryEscape(account)
	return connector.CheckoutResult{
		ProviderOrderID: req.ProviderRef,
		ExpiresAt:       order.ExpiresAt,
		NextAction:      connector.NextAction{Kind: connector.ActionRedirect, URL: page},
	}, nil
}

func (c *conn) HandleReturn(ctx context.Context, req connector.ReturnRequest) (connector.ReturnResult, error) {
	_, err := c.State(ctx, req.ProviderRef)
	if err != nil {
		return connector.ReturnResult{}, err
	}
	return connector.ReturnResult{ProviderRef: req.ProviderRef, ProviderOrderID: req.ProviderRef}, nil
}

func (c *conn) VerifyWebhook(context.Context, connector.WebhookRequest) error {
	return connector.ErrInvalidSignature
}

func (c *conn) ParseWebhook(context.Context, connector.WebhookRequest) ([]connector.Notification, error) {
	return nil, connector.ErrUnsupported
}

func (c *conn) FetchPayment(ctx context.Context, ref connector.PaymentRef) (connector.PaymentSnapshot, error) {
	id := ref.ProviderRef
	if id == "" {
		id = ref.ProviderOrderID
	}
	order, err := c.State(ctx, id)
	if err != nil || (ref.ProviderPaymentID != "" && order.PaymentID != ref.ProviderPaymentID) {
		if err == nil {
			err = connector.ErrNotFound
		}
		return connector.PaymentSnapshot{}, err
	}
	s := connector.PaymentSnapshot{
		ProviderRef: id, ProviderOrderID: id, ProviderPaymentID: order.PaymentID,
		Status: connector.PaymentProcessing, RawStatus: "awaiting_verification", Amount: order.Amount,
		Currency: "THB", Method: "promptpay", CreatedAt: order.CreatedAt,
	}
	if order.PaymentID != "" {
		s.Status, s.RawStatus = connector.PaymentSucceeded, "simulated_bank_transfer"
	}
	return s, nil
}

func (c *conn) AcceptDeviceEvent(token, source, sender string) bool {
	expected := c.cfg.SMSSender
	if source == "notification" {
		expected = c.cfg.NotificationPackage
	}
	want, got := sha256.Sum256([]byte(c.cfg.DeviceToken)), sha256.Sum256([]byte(token))
	return c.cfg.DeviceToken != "" && subtle.ConstantTimeCompare(want[:], got[:]) == 1 &&
		(source == "sms" || source == "notification") && expected != "" && strings.EqualFold(expected, sender)
}

// Confirm is called after the hub has reserved the bank reference and attempt
// durably. Repeating the same confirmation is safe.
func (c *conn) Confirm(ctx context.Context, ref string, amount int64, bankID string, at int64) error {
	order, err := c.State(ctx, ref)
	if err != nil {
		return err
	}
	if order.Amount != amount || bankID == "" || at < order.CreatedAt {
		return connector.ErrRejected
	}
	if order.PaymentID != "" {
		if order.PaymentID == bankID {
			return nil
		}
		return connector.ErrRejected
	}
	data, err := json.Marshal(receipt{BankID: bankID, At: at})
	if err != nil {
		return err
	}
	return c.deps.KV.Set(ctx, "receipt:"+ref, data, 0)
}
