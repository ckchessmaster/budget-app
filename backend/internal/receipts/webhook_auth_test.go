package receipts

import "testing"

func TestVerifyWebhookSecret(t *testing.T) {
	if VerifyWebhookSecret("", "") {
		t.Fatal("empty secret must never match")
	}
	if VerifyWebhookSecret("testsecret123", "") {
		t.Fatal("empty provided secret must not match")
	}
	if VerifyWebhookSecret("testsecret123", "wrong") {
		t.Fatal("mismatched secret must not match")
	}
	if !VerifyWebhookSecret("testsecret123", "testsecret123") {
		t.Fatal("exact secret should match")
	}
	if !VerifyWebhookSecret("  testsecret123  ", "testsecret123") {
		t.Fatal("trimmed secret should match")
	}
}
