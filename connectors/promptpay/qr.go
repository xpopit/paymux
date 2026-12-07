package promptpay

import (
	"fmt"
	"strings"
)

func recipient(kind, value string) (string, error) {
	value = strings.TrimSpace(value)
	var tag string
	var size int
	switch kind {
	case "mobile":
		tag, size = "01", 13
		switch {
		case len(value) == 10 && strings.HasPrefix(value, "0"):
			value = "0066" + value[1:]
		case len(value) == 12 && strings.HasPrefix(value, "+66"):
			value = "00" + value[1:]
		}
		if !strings.HasPrefix(value, "0066") || len(value) != size || value[4] == '0' {
			return "", fmt.Errorf("enter a Thai mobile number")
		}
	case "national_id", "tax_id":
		tag, size = "02", 13
	case "wallet":
		tag, size = "03", 15
	default:
		return "", fmt.Errorf("unsupported PromptPay recipient type")
	}
	if len(value) != size || strings.Trim(value, "0123456789") != "" {
		return "", fmt.Errorf("PromptPay recipient must have %d digits", size)
	}
	return tlv(tag, value), nil
}

func tlv(tag, value string) string {
	return fmt.Sprintf("%s%02d%s", tag, len(value), value)
}

// payload builds the Bank of Thailand's merchant-presented PromptPay QR
// (tag 29). THB amounts are in satang and are never rounded.
func payload(account string, amount int64) (string, error) {
	if amount <= 0 || amount > 999999999999 {
		return "", fmt.Errorf("PromptPay amount is outside the QR format's range")
	}
	decimal := fmt.Sprintf("%d.%02d", amount/100, amount%100)
	s := "000201010212" + tlv("29", "0016A000000677010111"+account) +
		"5303764" + tlv("54", decimal) + "5802TH6304"
	crc := uint16(0xffff)
	for i := range len(s) {
		crc ^= uint16(s[i]) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return fmt.Sprintf("%s%04X", s, crc), nil
}
