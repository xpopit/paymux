package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type PromptPayEvidence struct {
	ID, Source, QR, AttemptID string
	Amount                    int64
	ObservedAt                time.Time
}

func (db *DB) InsertPromptPayEvidence(ctx context.Context, account string, e PromptPayEvidence) error {
	return db.Write(ctx, func(tx Tx) error {
		var binding any
		if e.AttemptID != "" {
			binding = e.AttemptID
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO promptpay_evidence (account_id,id,source,amount,observed_at,qr,attempt_id)
			VALUES (?,?,?,?,?,?,?) ON CONFLICT (account_id,id) DO NOTHING`,
			account, e.ID, e.Source, e.Amount, e.ObservedAt.UnixMilli(), e.QR, binding)
		if err != nil || binding == nil {
			return err
		}
		var attempt string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(attempt_id,'') FROM promptpay_evidence WHERE account_id=? AND id=?`,
			account, e.ID).Scan(&attempt); err != nil {
			return err
		}
		if attempt != e.AttemptID {
			return ErrConflict
		}
		return nil
	})
}

func (db *DB) PromptPayCandidates(ctx context.Context, a Attempt, amount int64) ([]PromptPayEvidence, error) {
	var matches []PromptPayEvidence
	err := db.Read(ctx, func(q Querier) error {
		rows, err := q.QueryContext(ctx, `SELECT e.id,e.source,e.amount,e.observed_at,e.qr FROM promptpay_evidence e
			WHERE e.account_id=? AND e.amount=? AND (e.attempt_id=? OR (e.attempt_id IS NULL AND e.observed_at BETWEEN ? AND ?))
			AND NOT EXISTS (SELECT 1 FROM promptpay_verifications v WHERE v.account_id=e.account_id
				AND v.evidence_id=e.id AND v.attempt_id<>?)
			ORDER BY e.observed_at,e.id LIMIT 20`, a.ProviderAccountID, amount, a.ID,
			a.CreatedAt.UnixMilli(), a.CreatedAt.Add(24*time.Hour).UnixMilli(), a.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e PromptPayEvidence
			var observed int64
			if err := rows.Scan(&e.ID, &e.Source, &e.Amount, &observed, &e.QR); err != nil {
				return err
			}
			e.ObservedAt = time.UnixMilli(observed)
			matches = append(matches, e)
		}
		return rows.Err()
	})
	return matches, err
}

// PromptPayVerification returns the existing reservation for an attempt.
func (tx Tx) PromptPayVerification(ctx context.Context, attemptID string) (bankID, evidenceID string, verifiedAt int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT bank_id, COALESCE(evidence_id,''), verified_at FROM promptpay_verifications WHERE attempt_id=?`, attemptID).
		Scan(&bankID, &evidenceID, &verifiedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (tx Tx) CheckPromptPayEvidence(ctx context.Context, a Attempt, evidence string, amount int64) error {
	var observed int64
	err := tx.QueryRowContext(ctx, `SELECT observed_at FROM promptpay_evidence WHERE account_id=? AND id=? AND amount=?
		AND (attempt_id=? OR (attempt_id IS NULL AND observed_at BETWEEN ? AND ?))`, a.ProviderAccountID, evidence, amount, a.ID,
		a.CreatedAt.UnixMilli(), a.CreatedAt.Add(24*time.Hour).UnixMilli()).Scan(&observed)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (tx Tx) InsertPromptPayVerification(ctx context.Context, p Payment, a Attempt, bankID, evidence string, at int64) error {
	var evidenceID any
	if evidence != "" {
		evidenceID = evidence
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO promptpay_verifications
		(attempt_id,org_id,mode,bank_id,evidence_id,account_id,verified_at)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, a.ID, p.OrgID, p.Mode, bankID, evidenceID, a.ProviderAccountID, at)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}
