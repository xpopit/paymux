CREATE TABLE promptpay_evidence (
    account_id TEXT NOT NULL REFERENCES provider_accounts(id),
    id TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('sms', 'notification', 'slip')),
    amount BIGINT NOT NULL CHECK (amount > 0),
    observed_at BIGINT NOT NULL,
    qr TEXT NOT NULL DEFAULT '',
    attempt_id TEXT REFERENCES payment_attempts(id),
    CHECK ((source = 'slip' AND attempt_id IS NOT NULL) OR (source <> 'slip' AND attempt_id IS NULL)),
    PRIMARY KEY (account_id, id)
);

CREATE INDEX promptpay_evidence_match ON promptpay_evidence (account_id, amount, observed_at);

CREATE TABLE promptpay_verifications (
    attempt_id TEXT PRIMARY KEY REFERENCES payment_attempts(id),
    org_id TEXT NOT NULL,
    mode TEXT NOT NULL,
    bank_id TEXT NOT NULL,
    evidence_id TEXT,
    account_id TEXT NOT NULL REFERENCES provider_accounts(id),
    verified_at BIGINT NOT NULL,
    UNIQUE (org_id, mode, bank_id),
    UNIQUE (account_id, evidence_id),
    FOREIGN KEY (account_id, evidence_id) REFERENCES promptpay_evidence(account_id, id)
);
