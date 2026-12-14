package restapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestPhoneLinkOmitsLoopbackAddresses(t *testing.T) {
	cases := []struct {
		name   string
		origin string
		want   string
	}{
		{"no origin", "", ""},
		{"localhost", "https://localhost:8443", ""},
		{"localhost upper case", "https://LOCALHOST:8443", ""},
		{"ipv4 loopback", "https://127.0.0.1:8443", ""},
		{"other loopback ipv4", "https://127.8.9.10:8443", ""},
		{"ipv6 loopback", "https://[::1]:8443", ""},
		{"ipv4-mapped ipv6 loopback", "https://[::ffff:127.0.0.1]:8443", ""},
		{"ipv4-mapped ipv6 loopback in hex", "https://[::ffff:7f00:1]:8443", ""},
		{"localhost with trailing dot", "https://localhost.:8443", ""},
		{"localhost with trailing dot upper case", "https://LOCALHOST.:8443", ""},
		{"ipv4-mapped ipv6 real host", "https://[::ffff:192.168.1.20]:8443", "https://[::ffff:192.168.1.20]:8443/ui/"},
		{"real host", "https://factory.example.test:8443", "https://factory.example.test:8443/ui/"},
		{"lan address", "https://192.168.1.20:8443", "https://192.168.1.20:8443/ui/"},
		{"hostname containing localhost", "https://localhost.example.test", "https://localhost.example.test/ui/"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := phoneLink(c.origin); got != c.want {
				t.Fatalf("phoneLink(%q) = %q; want %q", c.origin, got, c.want)
			}
		})
	}
}

func TestPageLinkKeepsLoopbackForThisComputer(t *testing.T) {
	if got := pageLink("https://localhost:8443"); got != "https://localhost:8443/ui/" {
		t.Fatalf("pageLink(localhost) = %q; browser notifications on this computer keep the link", got)
	}
	if got := pageLink(""); got != "" {
		t.Fatalf("pageLink(empty) = %q; want no link", got)
	}
}

func TestPhoneAlertFromLoopbackOriginSendsNoLinkButKeepsText(t *testing.T) {
	service := &fakeAlertService{}
	server := httptest.NewServer(service)
	defer server.Close()
	h, inbox, _ := newAlertHandler(t, 9)
	admin := namedPrincipalToken("admin")
	link := server.URL + "/loopback-topic-secret"

	if response := postAlerts(t, h, admin, `{"action":"save","url":"`+link+`","origin":"https://localhost:8443"}`); response.Code != http.StatusOK {
		t.Fatalf("save: %d %s", response.Code, response.Body.String())
	}
	inbox.finish("admin", 1, "Fix the menu colours", restjobs.StatusSucceeded)
	if err := h.SendPhoneAlerts(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := service.messages()
	if len(got) != 1 {
		t.Fatalf("want one message, got %+v", got)
	}
	if got[0].click != "" {
		t.Fatalf("loopback origin sent a click link %q", got[0].click)
	}
	if got[0].title != `"Fix the menu colours" is finished` || got[0].body != "Check the result before you use it." {
		t.Fatalf("message without a link reads wrong: %+v", got[0])
	}
	if strings.Contains(got[0].body, "localhost") {
		t.Fatalf("message body mentions the loopback address: %q", got[0].body)
	}
}

func TestPhoneAlertOnPublicNtfyNeverNamesTheRequest(t *testing.T) {
	service := &fakeAlertService{}
	server := httptest.NewServer(service)
	defer server.Close()
	h, inbox, _ := newAlertHandler(t, 10)
	h.alerts.client = &http.Client{Transport: redirectTransport{strings.TrimPrefix(server.URL, "http://")}}
	admin := namedPrincipalToken("admin")

	if response := postAlerts(t, h, admin, `{"action":"save","url":"https://NTFY.sh./public-topic-secret","origin":"https://factory.example.test"}`); response.Code != http.StatusOK {
		t.Fatalf("save: %d %s", response.Code, response.Body.String())
	}
	inbox.finish("admin", 1, "Fix the menu colours", restjobs.StatusSucceeded)
	if err := h.SendPhoneAlerts(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := service.messages()
	if len(got) != 1 {
		t.Fatalf("want one message, got %+v", got)
	}
	if got[0].title != "A request is finished" || strings.Contains(got[0].title+got[0].body+got[0].click, "menu") {
		t.Fatalf("a message through public ntfy.sh named the request: %+v", got[0])
	}
	if got[0].click != "https://factory.example.test/ui/" {
		t.Fatalf("click link = %q; want the Factory front page", got[0].click)
	}
}

func TestPublicAlertRelayIsOnlyNtfySh(t *testing.T) {
	cases := map[string]bool{
		"https://ntfy.sh/topic":                       true,
		"https://NTFY.SH./topic":                      true,
		"https://ntfy.example.com/topic":              false,
		"https://ntfy.sh.example.com/topic":           false,
		"https://hooks.slack.com/services/a/b/c":      false,
		"https://discord.com/api/webhooks/1/abcdefgh": false,
	}
	for link, want := range cases {
		if got := publicAlertRelay(link); got != want {
			t.Errorf("publicAlertRelay(%q) = %v; want %v", link, got, want)
		}
	}
}

// TestPhoneAlertNamesTheRequestOnlyOffTheNtfyShService sends one finished request to each kind of link and
// checks the words that arrive. Slack, Discord and another ntfy server get the request's title; any link
// that could reach the public ntfy.sh service, however its host is written, gets the unnamed wording.
func TestPhoneAlertNamesTheRequestOnlyOffTheNtfyShService(t *testing.T) {
	for link, named := range map[string]bool{
		"https://hooks.slack.com/services/T0/B0/x": true,
		"https://discord.com/api/webhooks/1/x":     true,
		"https://ntfy.example.com/topic":           true,
		"https://ntfy.sh.example.com/topic":        true,
		"https://myntfy.sh/topic":                  true,
		"https://ntfy.sh/topic":                    false,
		"https://NTFY.SH/topic":                    false,
		"https://ntfy.sh../topic":                  false,
		"https://ntfy.sh:443/topic":                false,
		"https://www.ntfy.sh/topic":                false,
		"https://Push.NTFY.sh./topic":              false,
		"https://user@ntfy.sh/topic":               false,
		"https://hooks.slack.com@ntfy.sh/topic":    false,
		"https://ntfy。sh/topic":                    false,
		"https://ｎｔｆｙ.sh/topic":                    false,
	} {
		service := &fakeAlertService{}
		server := httptest.NewServer(service)
		h, inbox, _ := newAlertHandler(t, 11)
		h.alerts.client = &http.Client{Transport: redirectTransport{strings.TrimPrefix(server.URL, "http://")}}
		if response := postAlerts(t, h, namedPrincipalToken("admin"), `{"action":"save","url":"`+link+`"}`); response.Code != http.StatusOK {
			t.Fatalf("%s: save: %d %s", link, response.Code, response.Body.String())
		}
		inbox.finish("admin", 1, "Fix the menu colours", restjobs.StatusSucceeded)
		if err := h.SendPhoneAlerts(context.Background()); err != nil {
			t.Fatalf("%s: %v", link, err)
		}
		server.Close()
		got := service.messages()
		if len(got) != 1 {
			t.Fatalf("%s: want one message, got %+v", link, got)
		}
		text := got[0].title + got[0].body
		if named != strings.Contains(text, "Fix the menu colours") {
			t.Errorf("%s: message %+v; want named=%v", link, got[0], named)
		}
		if !named && !strings.Contains(text, "A request is finished") {
			t.Errorf("%s: message %+v; want the unnamed wording", link, got[0])
		}
	}
}
