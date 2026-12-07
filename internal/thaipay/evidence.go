package thaipay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/velixio/paymux/connectors/promptpay"
	"github.com/velixio/paymux/internal/audit"
	"github.com/velixio/paymux/internal/checkout"
	"github.com/velixio/paymux/internal/store"
	"github.com/velixio/paymux/pkg/connector"
	"github.com/velixio/paymux/pkg/connector/money"
)

var (
	ErrEvidence    = errors.New("evidence does not show one identifiable incoming THB amount")
	ErrConflict    = errors.New("this transfer, evidence, or attempt is already assigned")
	ErrInvalid     = errors.New("check the amount, reference, and PromptPay attempt")
	number         = `([0-9]{1,3}(?:,[0-9]{3})+(?:\.[0-9]{2})?|[0-9]{1,10}(?:\.[0-9]{2})?)`
	amountPattern  = regexp.MustCompile(`(?i)(?:^|[^0-9.,])` + number + `\s*(?:THB\b|บาท)|(?:\bTHB\s+|฿\s*)` + number + `(?:$|[^0-9.,])`)
	creditPattern  = regexp.MustCompile(`(?i)\breceived\b|\bcredited\b|เงินเข้า|รับโอน|ได้รับเงิน`)
	oneTimeCode    = regexp.MustCompile(`(?i)\bOTP\b|verification code|รหัสยืนยัน`)
	balancePattern = regexp.MustCompile(`(?i)\b(?:balance|bal)\b|คงเหลือ`)
	bankReference  = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._/-]{5,79}$`)
)

type Service struct {
	DB   *store.DB
	Flow *checkout.Service
}

type Evidence = store.PromptPayEvidence

func readAmount(text string, requireCredit bool) (int64, error) {
	text = strings.Map(func(r rune) rune {
		if r >= '๐' && r <= '๙' {
			return '0' + r - '๐'
		}
		if r == '\u00a0' {
			return ' '
		}
		return r
	}, text)
	if requireCredit {
		credit := creditPattern.FindStringIndex(text)
		if credit == nil || oneTimeCode.MatchString(text) {
			return 0, ErrEvidence
		}
		if balance := balancePattern.FindStringIndex(text[credit[1]:]); balance != nil {
			text = text[:credit[1]+balance[0]]
		}
	}
	var amount int64
	for _, match := range amountPattern.FindAllStringSubmatch(text, -1) {
		digits := match[1] + match[2]
		value, err := money.ParseDecimal(strings.ReplaceAll(digits, ",", ""), "THB")
		if err != nil || value <= 0 || (amount != 0 && amount != value) {
			return 0, ErrEvidence
		}
		amount = value
	}
	if amount == 0 {
		return 0, ErrEvidence
	}
	return amount, nil
}

func digest(raw []byte) string {
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}

func (s *Service) insert(ctx context.Context, account string, e Evidence) error {
	err := s.DB.InsertPromptPayEvidence(ctx, account, e)
	if errors.Is(err, store.ErrConflict) {
		return ErrConflict
	}
	return err
}

func (s *Service) controller(ctx context.Context, account string) (promptpay.Controller, error) {
	live, err := s.Flow.LiveConnector(ctx, account)
	if err != nil {
		return nil, err
	}
	c, ok := live.Connector.(promptpay.Controller)
	if !ok {
		return nil, connector.ErrNotFound
	}
	return c, nil
}

type deviceEvent struct {
	Source     string `json:"source"`
	Sender     string `json:"sender"`
	Text       string `json:"text"`
	ObservedAt int64  `json:"observed_at"`
}

func (s *Service) Ingest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 12<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var input deviceEvent
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF ||
		len(input.Text) > 4096 || len(input.Sender) > 255 {
		http.Error(w, "invalid evidence", http.StatusBadRequest)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	account := r.PathValue("account")
	c, err := s.controller(r.Context(), account)
	if !ok || err != nil || !c.AcceptDeviceEvent(token, input.Source, input.Sender) {
		http.Error(w, "device authentication failed", http.StatusUnauthorized)
		return
	}
	at := time.UnixMilli(input.ObservedAt)
	now := time.Now()
	amount, err := readAmount(input.Text, true)
	if err != nil || at.Before(now.Add(-7*24*time.Hour)) || at.After(now.Add(5*time.Minute)) {
		http.Error(w, "no eligible incoming THB transfer", http.StatusUnprocessableEntity)
		return
	}
	canonical, _ := json.Marshal(input)
	e := Evidence{ID: digest(canonical), Source: input.Source, Amount: amount, ObservedAt: at}
	if err := s.insert(r.Context(), account, e); err != nil {
		http.Error(w, "evidence unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) Candidates(ctx context.Context, a store.Attempt, amount int64) ([]Evidence, error) {
	return s.DB.PromptPayCandidates(ctx, a, amount)
}

func (s *Service) Verify(ctx context.Context, actor audit.Actor, p store.Payment, a store.Attempt, amount int64, reference, evidence string) error {
	reference = strings.ToUpper(strings.TrimSpace(reference))
	if p.Mode != "test" || p.ID != a.PaymentID || p.OrgID != a.OrgID || p.Mode != a.Mode || p.Currency != "THB" || p.Amount != amount ||
		!bankReference.MatchString(reference) {
		return ErrInvalid
	}
	c, err := s.controller(ctx, a.ProviderAccountID)
	if err != nil {
		return err
	}
	order, err := c.State(ctx, a.ProviderRef)
	if err != nil {
		return err
	}
	if order.Amount != amount {
		return ErrInvalid
	}
	id := "pp_" + digest([]byte(reference))
	var at int64
	err = s.DB.Write(ctx, func(tx store.Tx) error {
		prior, priorEvidence, verifiedAt, err := tx.PromptPayVerification(ctx, a.ID)
		if err == nil {
			if prior != id || priorEvidence != evidence {
				return ErrConflict
			}
			at = verifiedAt
			return nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		at = time.Now().UnixMilli()
		if evidence != "" {
			err := tx.CheckPromptPayEvidence(ctx, a, evidence, amount)
			if errors.Is(err, store.ErrNotFound) {
				return ErrInvalid
			}
			if err != nil {
				return err
			}
		}
		err = tx.InsertPromptPayVerification(ctx, p, a, id, evidence, at)
		if errors.Is(err, store.ErrConflict) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, OrgID: p.OrgID, Action: "promptpay.simulate", Target: p.ID,
			After: map[string]any{"attempt": a.ID, "bank_id": id, "evidence": evidence, "amount": amount, "currency": "THB"}})
	})
	if err != nil {
		return err
	}
	if err := c.Confirm(ctx, a.ProviderRef, amount, id, at); err != nil {
		return fmt.Errorf("record verified PromptPay transfer: %w", err)
	}
	_, err = s.Flow.SyncAttempt(ctx, a.ID)
	return err
}
