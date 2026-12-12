package restapi

import "testing"

func TestAlertServiceNamesTheHostTheWayTheServerWritesIt(t *testing.T) {
	for _, tc := range []struct {
		link, service, host string
	}{
		{"https://ntfy.sh/topic", "ntfy", "ntfy.sh"},
		{"https://NTFY.SH/topic", "ntfy", "ntfy.sh"},
		{"https://ntfy.sh./topic", "ntfy", "ntfy.sh"},
		{"https://ntfy.sh.evil.com/topic", "ntfy", "ntfy.sh.evil.com"},
		{"https://ntfy.example.com:8443/topic", "ntfy", "ntfy.example.com"},
		{"https://HOOKS.SLACK.COM/services/T/B/X", "slack", "hooks.slack.com"},
		{"https://Discord.com./api/webhooks/1/x", "discord", "discord.com"},
	} {
		service, host := alertService(tc.link)
		if service != tc.service || host != tc.host {
			t.Fatalf("%s: got %q %q, want %q %q", tc.link, service, host, tc.service, tc.host)
		}
	}
}
