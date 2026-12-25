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
	} {
		v, err := (&Engine{}).NewVPN([]byte(conf))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if string(v.conf) != plain {
			t.Errorf("%s: the VPN gets\n%s", name, v.conf)
		}
	}
	windows := strings.ReplaceAll(plain, "\n", "\r\n")
	if v, err := (&Engine{}).NewVPN([]byte(windows)); err != nil || string(v.conf) != windows {
		t.Errorf("a file with only IPv4 changed: %v", err)
	}
	for name, conf := range map[string]string{
		"address":     file("Address = fc00::2/128\n", "AllowedIPs = 0.0.0.0/0\n", server),
		"allowed IPs": file("Address = 10.64.0.2/32\n", "AllowedIPs = ::/0\n", server),
		"server":      file("Address = 10.64.0.2/32\n", "AllowedIPs = 0.0.0.0/0\n", "[2001:db8::1]:51820"),
	} {
		if _, err := (&Engine{}).NewVPN([]byte(conf)); err == nil || !strings.Contains(err.Error(), "IPv4") {
			t.Errorf("only IPv6 as %s: %v", name, err)
		}
	}
}
