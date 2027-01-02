package wire

import (
	"strings"
	"testing"
)

func TestSiteName(t *testing.T) {
	long := strings.Repeat("a", 63)
	for _, name := range []string{"shop.example", "www.shop-1.example", "1.example", "xn--bcher-kva.example", long + ".example"} {
		if !SiteName(name) {
			t.Errorf("%q does not count as a site", name)
		}
	}
	for _, name := range []string{"", ".", "shop", "a.b", "example.", ".example", "shop..example", "*.example", "shop.*", "Shop.example", "bücher.example", "shop.example:443", "https://shop.example", "shop.example/x", "me@shop.example",
		"shop.example?x", "shop.example#x", " shop.example", "shop.example ", "shop.example\n", "shop_1.example", "-a.example", "a-.example", long + "a.example", strings.Repeat("a.", 124) + "example",
		"127.0.0.1", "1.2.3.4", "0x7f.1", "1.0x7f000001", "2130706433", "[::1]", "::1", "a.1", "localhost", "x.localhost", "printer.local", "nas.lan", "db.internal", "own-models.workmate", "x.onion", "1.0.0.127.in-addr.arpa", "shop.example%00"} {
		if SiteName(name) {
			t.Errorf("%q counts as a site", name)
		}
	}
}
