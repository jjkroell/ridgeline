package mail

import "testing"

func TestReservedDomain(t *testing.T) {
	for addr, want := range map[string]bool{
		"test01@example.com": true, "a@EXAMPLE.org": true, "a@mail.example.net": true, "a@host.test": true,
		"a@x.invalid": true, "a@localhost": true, "a@meshcore.io": false, "a@gmail.com": false, "a@notexample.com": false,
	} {
		if got := reservedDomain(addr); got != want {
			t.Errorf("reservedDomain(%q) = %v, want %v", addr, got, want)
		}
	}
}
