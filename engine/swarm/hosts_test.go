package swarm

import "testing"

func TestHostAllowed(t *testing.T) {
	list := []string{"example.com", "*.shop.test", " Mixed.Case.ORG "}
	cases := map[string]bool{
		"example.com":      true,
		"EXAMPLE.com.":     true,
		"www.example.com":  false, // exact entries do not cover subdomains
		"evil-example.com": false,
		"example.com.evil": false,
		"shop.test":        true,
		"a.b.shop.test":    true,
		"notshop.test":     false,
		"mixed.case.org":   true,
		"":                 false,
	}
	for host, want := range cases {
		if got := HostAllowed(list, host); got != want {
			t.Errorf("HostAllowed(%q) = %v, want %v", host, got, want)
		}
	}
	if HostAllowed(nil, "example.com") {
		t.Error("empty list allowed a host")
	}
	if !HostAllowed([]string{"*"}, "anything.io") {
		t.Error("* did not allow")
	}
}
