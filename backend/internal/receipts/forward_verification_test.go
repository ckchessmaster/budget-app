package receipts

import "testing"

func TestIsGmailForwardingVerification(t *testing.T) {
	if !IsGmailForwardingVerification("forwarding-noreply@google.com") {
		t.Fatal("expected exact Gmail forwarding sender to match")
	}
	if !IsGmailForwardingVerification("Gmail Team <Forwarding-NoReply@Google.com>") {
		t.Fatal("expected display-name Gmail forwarding sender to match case-insensitively")
	}
	if IsGmailForwardingVerification("auto-confirm@amazon.com") {
		t.Fatal("amazon sender must not match Gmail verification")
	}
	if IsGmailForwardingVerification("") {
		t.Fatal("empty sender must not match")
	}
}

func TestExtractGmailConfirmationCode(t *testing.T) {
	tests := []struct {
		name     string
		subject  string
		text     string
		html     string
		wantCode string
		wantOK   bool
	}{
		{
			name:     "spec sample plain text",
			subject:  "Gmail Forwarding Confirmation - Receive Mail from user@gmail.com",
			text:     "Confirmation code: 48291038\nPlease enter this confirmation code in Gmail settings.",
			wantCode: "48291038",
			wantOK:   true,
		},
		{
			name:     "html body with tags",
			subject:  "Gmail Forwarding Confirmation",
			html:     "<div><p><span>Confirmation code:</span> <strong>123456</strong></p></div>",
			wantCode: "123456",
			wantOK:   true,
		},
		{
			name:     "code in subject fallback",
			subject:  "Gmail Forwarding Confirmation (#987654321)",
			text:     "Please click the link or enter the code above.",
			wantCode: "987654321",
			wantOK:   true,
		},
		{
			name:    "non verification email without code",
			subject: "Welcome to Gmail",
			text:    "No digits here.",
			wantOK:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, ok := ExtractGmailConfirmationCode(tc.subject, tc.text, tc.html)
			if ok != tc.wantOK {
				t.Fatalf("ExtractGmailConfirmationCode() ok = %v, want %v (code=%q)", ok, tc.wantOK, code)
			}
			if code != tc.wantCode {
				t.Fatalf("ExtractGmailConfirmationCode() code = %q, want %q", code, tc.wantCode)
			}
		})
	}
}

func TestExtractGmailConfirmationLink(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		html     string
		wantLink string
		wantOK   bool
	}{
		{
			name:     "plain text mail-settings link",
			text:     "Please click the link below to confirm the request:\nhttps://mail-settings.google.com/mail/vf-%5BANGjdJ-xyz123%5D-abc\n\nIf you accidentally clicked...",
			wantLink: "https://mail-settings.google.com/mail/vf-%5BANGjdJ-xyz123%5D-abc",
			wantOK:   true,
		},
		{
			name:     "html anchor with escaped query params and trailing period",
			html:     `<p>Click <a href="https://mail.google.com/mail/vf-abc123?hl=en&amp;ui=2">confirm</a>. Help: https://support.google.com/mail/answer/10957.</p>`,
			wantLink: "https://mail.google.com/mail/vf-abc123?hl=en&ui=2",
			wantOK:   true,
		},
		{
			name:   "rejects non-mail support link and untrusted domains",
			text:   "Learn more at https://support.google.com/mail/answer/10957 or https://evil.example.com/mail/vf-123",
			html:   `<a href="http://mail-settings.google.com/mail/vf-insecure">http only</a>`,
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			link, ok := ExtractGmailConfirmationLink(tc.text, tc.html)
			if ok != tc.wantOK {
				t.Fatalf("ExtractGmailConfirmationLink() ok = %v, want %v (link=%q)", ok, tc.wantOK, link)
			}
			if link != tc.wantLink {
				t.Fatalf("ExtractGmailConfirmationLink() link = %q, want %q", link, tc.wantLink)
			}
		})
	}
}
