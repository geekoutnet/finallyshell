package aicli

import "testing"

func TestAccountNotice(t *testing.T) {
	for reply, want := range map[string]bool{
		"\n⚠ You do not have a valid license of this product. Please contact your administrator to request a license. (#3501)\n": true,
		"⚠ Eligibility check failed: Gemini is not currently available in your location.":                                        true,
		"PRETTY_NAME is Debian GNU/Linux 12 (bookworm).":                                                                         false,
		"⚠ The disk is 95% full: clean /var/log first.":                                                                          false,
		"": false,
	} {
		if got := accountNotice(reply) != ""; got != want {
			t.Errorf("accountNotice(%q) = %v, want %v", reply, got, want)
		}
	}
}
