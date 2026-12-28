package box

import (
	"strings"
	"testing"
)

func TestVPNFileKeepsOnlyIPv4(t *testing.T) {
	file := func(address, allowed, endpoint string) string {
		return "[Interface]\n# Device: Made Up\nPrivateKey = a+b/c=\n" + address + "DNS = 10.64.0.1\n\n[Peer]\nPublicKey = d+e/f=\n" + allowed + "Endpoint = " + endpoint + "\n"
	}
	const server = "203.0.113.1:51820"
	plain := file("Address = 10.64.0.2/32\n", "AllowedIPs = 0.0.0.0/0\n", server)
	for name, conf := range map[string]string{
		"only IPv4":             plain,
		"both on one line":      file("Address = 10.64.0.2/32,fc00::2/128\n", "AllowedIPs = 0.0.0.0/0,::0/0\n", server),
		"IPv6 first":            file("Address = fc00::2/128, 10.64.0.2/32\n", "AllowedIPs = ::/0, 0.0.0.0/0\n", server),
		"on lines of their own": file("Address = 10.64.0.2/32\nAddress = fc00::2/128\n", "AllowedIPs = 0.0.0.0/0\nAllowedIPs = ::/0\n", server),
		"a comment behind both": file("Address = 10.64.0.2/32,fc00::2/128 # home: fc00::3, 10.64.0.3/32\n", "AllowedIPs = 0.0.0.0/0, ::/0; all: 192.0.2.0/24, ::1\n", server),
	} {
		v, err := (&Engine{}).NewVPN([]byte(conf))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if string(v.conf) != plain {
			t.Errorf("%s: the VPN gets\n%s", name, v.conf)
		}
	}
	for name, conf := range map[string]string{
		"no comment":                plain,
		"a comment with #":          file("Address = 10.64.0.2/32 # note: laptop\n", "AllowedIPs = 0.0.0.0/0 # not ::/0\n", server),
		"a comment with ;":          file("Address = 10.64.0.2/32 ; note: laptop\n", "AllowedIPs = 0.0.0.0/0 ; not ::/0\n", server),
		"no space before a comment": file("Address = 10.64.0.2/32#note: laptop\n", "AllowedIPs = 0.0.0.0/0;not ::/0\n", server),
		"a comment behind a list":   file("Address = 10.64.0.2/32, 10.64.0.3/32 # one, two: both\n", "AllowedIPs = 0.0.0.0/1, 128.0.0.0/1\n", server),
	} {
		for _, conf := range []string{conf, strings.ReplaceAll(conf, "\n", "\r\n")} {
			if v, err := (&Engine{}).NewVPN([]byte(conf)); err != nil {
				t.Errorf("only IPv4, %s: %v", name, err)
			} else if string(v.conf) != conf {
				t.Errorf("only IPv4, %s: the VPN gets\n%q", name, v.conf)
			}
		}
	}
	for name, conf := range map[string]string{
		"address":                         file("Address = fc00::2/128\n", "AllowedIPs = 0.0.0.0/0\n", server),
		"address, with IPv4 in a comment": file("Address = fc00::2/128 # before, 10.64.0.2/32\n", "AllowedIPs = 0.0.0.0/0\n", server),
		"allowed IPs":                     file("Address = 10.64.0.2/32\n", "AllowedIPs = ::/0\n", server),
		"server":                          file("Address = 10.64.0.2/32\n", "AllowedIPs = 0.0.0.0/0\n", "[2001:db8::1]:51820"),
	} {
		if _, err := (&Engine{}).NewVPN([]byte(conf)); err == nil || !strings.Contains(err.Error(), "IPv4") {
			t.Errorf("only IPv6 as %s: %v", name, err)
		}
	}
}
