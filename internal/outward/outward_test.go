package outward

import "testing"

func TestOnlyTheInternet(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "10.0.0.1", "172.16.3.4", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "224.0.0.1", "255.255.255.255", "[::1]", "[::]", "[fe80::1]", "[fd7a:115c:a1e0::1]", "[::ffff:10.0.0.1]", "[64:ff9b::a00:1]", "[2002:a00:1::]", "[2001::1]"} {
		if Only("tcp", a+":443", nil) == nil {
			t.Errorf("%s is no address on the internet", a)
		}
	}
	for _, a := range []string{"142.250.1.95", "[2a00:1450:4000::5f]"} {
		if Only("tcp", a+":443", nil) != nil {
			t.Errorf("%s is refused", a)
		}
	}
	if Only("tcp", "a name", nil) == nil {
		t.Error("something without an address goes")
	}
}
