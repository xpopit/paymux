package thaipay

import (
	"errors"
	"testing"
)

func TestPromptPayEvidenceAmount(t *testing.T) {
	for _, tc := range []struct {
		text   string
		amount int64
	}{
		{"เงินเข้า ๑๒๓.๔๕ บาท คงเหลือ 200.00 บาท", 12345},
		{"Received 1,234.00 THB, balance THB 3500.00", 123400},
		{"Credited THB 100", 10000},
		{"ได้รับเงิน ฿123.45", 12345},
		{"Sent 123.45 THB", 0},
		{"Received THB 123.456", 0},
		{"Received 12,34.00 THB", 0},
		{"Received 123.45 THB and 45.00 THB", 0},
	} {
		amount, err := readAmount(tc.text, true)
		if amount != tc.amount || (tc.amount == 0 && !errors.Is(err, ErrEvidence)) || (tc.amount > 0 && err != nil) {
			t.Errorf("readAmount(%q) = (%d, %v), want %d", tc.text, amount, err, tc.amount)
		}
	}
}
