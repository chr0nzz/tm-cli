package answers

import (
	"net/netip"
	"strings"
	"testing"
)

func TestParseTrustedProxies(t *testing.T) {
	cases := []struct {
		in, want string
		fails    bool
	}{
		{"100.64.0.5", "100.64.0.5", false},
		{" 100.64.0.5 , 192.168.1.0/24 ", "100.64.0.5,192.168.1.0/24", false},
		{"192.168.1.7/24", "192.168.1.0/24", false},
		{"10.0.0.0/8,fd00::/16", "10.0.0.0/8,fd00::/16", false},
		{"::1,127.0.0.1", "::1,127.0.0.1", false},
		{"10.0.0.1,10.0.0.1,", "10.0.0.1", false},
		{"::ffff:10.1.2.3", "10.1.2.3", false},
		{"::ffff:10.0.0.0/104", "10.0.0.0/8", false},
		{"", "", true},
		{" , ", "", true},
		{"*", "", true},
		{"10.0.0.1,*", "", true},
		{"0.0.0.0/0", "", true},
		{"::/0", "", true},
		{"10.0.0.1,0.0.0.0/0", "", true},
		{"10.0.0.0/7", "", true},
		{"fc00::/7", "", true},
		{"fd00::/15", "", true},
		{"::ffff:0.0.0.0/96", "", true},
		{"::ffff:0.0.0.0/100", "", true},
		{"::ffff:0.0.0.0/64", "", true},
		{"fe80::1%eth0", "", true},
		{"10.0.0.1 10.0.0.2", "", true},
		{"10.0.0.1;rm -rf /", "", true},
		{"10.0.0.1'", "", true},
		{"10.0.0.1\nX=1", "", true},
		{"example.com", "", true},
		{"10.0.0.0/33", "", true},
	}
	for _, c := range cases {
		got, err := ParseTrustedProxies(c.in)
		if c.fails != (err != nil) || got != c.want {
			t.Errorf("%q: got %q, %v", c.in, got, err)
		}
	}
}

func TestCheckTrustedProxiesAcceptsTheV1DefaultOnly(t *testing.T) {
	if err := CheckTrustedProxies(V1TrustedProxies); err != nil {
		t.Fatalf("the v1 default is refused: %v", err)
	}
	if _, err := ParseTrustedProxies(V1TrustedProxies); err == nil {
		t.Fatal("a user list as wide as fc00::/7 is accepted")
	}
	for _, bad := range []string{"*", "0.0.0.0/0", "::/0", "10.0.0.1\"", "", "a", "::ffff:0.0.0.0/64", "::ffff:10.0.0.0/90"} {
		if CheckTrustedProxies(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCheckProxyPrefix(t *testing.T) {
	cases := map[string]bool{
		"10.0.0.0/8":     true,
		"10.0.0.0/7":     false,
		"0.0.0.0/0":      false,
		"fd00::/16":      true,
		"fd00::/15":      false,
		"::/0":           false,
		"172.18.0.0/16":  true,
		"fd00:1::/64":    true,
		"192.168.1.1/32": true,
	}
	for in, ok := range cases {
		err := CheckProxyPrefix(netip.MustParsePrefix(in))
		if ok != (err == nil) {
			t.Errorf("%s: %v", in, err)
		}
	}
	if CheckProxyPrefix(netip.Prefix{}) == nil {
		t.Error("an invalid prefix is accepted")
	}
}

func TestEveryAddressIsNamedAsSuch(t *testing.T) {
	for _, in := range []string{"*", "0.0.0.0/0", "::/0", "10.0.0.1,*"} {
		if _, err := ParseTrustedProxies(in); err == nil || !strings.Contains(err.Error(), "every") {
			t.Errorf("%q: %v", in, err)
		}
	}
	for _, p := range []string{"0.0.0.0/0", "::/0"} {
		if err := CheckProxyPrefix(netip.MustParsePrefix(p)); err == nil || !strings.Contains(err.Error(), "every address") {
			t.Errorf("%s: %v", p, err)
		}
	}
}
