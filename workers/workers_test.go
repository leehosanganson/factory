package workers

import "testing"

func TestParseVersion(t *testing.T) {
	for output, want := range map[string]string{
		"2.1.358 (Claude Code)\n":          "2.1.358",
		"codex-cli 0.180.0":                "0.180.0",
		"v24.1.0":                          "24.1.0",
		"Docker version 29.1.3, build abc": "29.1.3",
		"GNU bash, version 5.3.3(1)":       "5.3.3",
		"1.13.0-beta.1":                    "1.13.0",
		"hello":                            "",
		"12":                               "",
		"key sk-ant-1.2.3":                 "",
		"key a1.2.3b":                      "",
		"1234567.1.2":                      "",
	} {
		if got := ParseVersion(output); got != want {
			t.Errorf("ParseVersion(%q) = %q, want %q", output, got, want)
		}
	}
}

func TestOlder(t *testing.T) {
	for _, test := range []struct {
		a, b string
		want bool
	}{
		{"1.9.0", "1.10.0", true}, {"1.10.0", "1.9.0", false}, {"1.3.0", "1.3.0", false},
		{"1.3", "1.3.0", false}, {"1.3", "1.3.1", true}, {"2.0.0", "1.99.99", false},
	} {
		if got := Older(test.a, test.b); got != test.want {
			t.Errorf("Older(%s, %s) = %v", test.a, test.b, got)
		}
	}
}
