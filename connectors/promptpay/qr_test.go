package promptpay

import "testing"

func TestThaiQRKnownPayload(t *testing.T) {
	for _, number := range []string{"0812345678", "+66812345678", "0066812345678"} {
		encoded, err := recipient("mobile", number)
		if err != nil {
			t.Fatal(err)
		}
		got, err := payload(encoded, 12345)
		const want = "00020101021229370016A0000006770101110113006681234567853037645406123.455802TH6304B5E2"
		if err != nil || got != want {
			t.Fatalf("payload = %q, %v", got, err)
		}
	}
	if _, err := recipient("mobile", "0066012345678"); err == nil {
		t.Fatal("accepted malformed recipient")
	}
	if _, err := payload("", 0); err == nil {
		t.Fatal("accepted zero amount")
	}
}
