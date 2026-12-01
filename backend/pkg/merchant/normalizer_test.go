package merchant

import "testing"

func TestStandardNormalizer(t *testing.T) {
	n := NewStandardNormalizer()

	cases := []struct {
		raw  string
		want string
	}{
		{"SQ *COFFEE SHOP #1204", "Coffee Shop"},
		{"AMZN Mktp US*2A4F12", "Amazon"},
		{"WAL-MART #2820 ATLANTA GA", "Walmart"},
		{"TST* BURGER BISTRO", "Burger Bistro"},
		{"PAYPAL *SPOTIFY 12345 US", "Spotify"},
		{"WalmartXXXXXXXXXXXXXXX XXXXXX6546 AR", "Walmart.com"},
		{"WALMARTXXXXXXXXXXX2816 BENTONVILLE AR", "Walmart.com"},
		{"Walmart200015568412816 BENTONVILLE USA", "Walmart.com"},
		{"WALMART.COM BENTONVILLE USA", "Walmart.com"},
		{"Walmart200015574479334 8009666546 AR", "Walmart.com"},
		{"WM SUPERCENTER #2920 ORANGE PARK USA", "Walmart"},
		{"Walmart", "Walmart"},
		{"AMAZON MKTPL*QF1RB9O93 SEATTLE WA", "Amazon"},
		{"AMAZON MKTPLACE PMTS SEATTLE USA", "Amazon"},
		{"AMAZON DIGI* J37UV5SL3 SEATTLE WA", "Amazon"},
		{"TARGET.COM BROOKLYN PARK USA", "Target.com"},
		{"PWP*PRIVACY 202 11242229 8261", "Pwp*privacy 202"},
		{"DD *DOORDASH SAN FRANCISCO USA", "Dd *doordash San Francisco"},
	}

	for _, tc := range cases {
		got := n.Clean(tc.raw)
		if got != tc.want {
			t.Errorf("Clean(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
