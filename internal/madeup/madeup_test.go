package madeup

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestOnlyWindowsNeedsTheSetting(t *testing.T) {
	for _, x := range []struct {
		system, setting string
		may             bool
	}{{"windows", "", false}, {"windows", "0", false}, {"windows", "1", true}, {"linux", "", true}, {"darwin", "", true}} {
		if may(x.system, x.setting) != x.may {
			t.Errorf("%s with %q: %v", x.system, x.setting, !x.may)
		}
	}
}

func TestOtherTagsAreNoticed(t *testing.T) {
	for _, x := range []struct {
		built, app string
		same       bool
	}{
		{"a,b", "a,b\n", true},
		{"check,b,a", "a,b\n", true},
		{"check", "a,b\n", false},
		{"", "a,b\n", false},
		{"a", "a,b\n", false},
		{"a,b,c", "a,b\n", false},
	} {
		if err := compare(x.built, x.app); (err == nil) != x.same {
			t.Errorf("%q beside %q: %v", x.built, x.app, err)
		}
	}
	if _, err := appTags(); err != nil {
		t.Error(err)
	}
}

// listening is what listens beyond this computer, by package. What gets a
// loopback address is fine.
var listening = map[string]*regexp.Regexp{
	"net":                                    regexp.MustCompile(`^Listen(Packet|TCP|UDP|IP|MulticastUDP|Config)?$`),
	"net/http":                               regexp.MustCompile(`^ListenAndServe`),
	"crypto/tls":                             regexp.MustCompile(`^Listen$`),
	"tailscale.com/tsnet":                    regexp.MustCompile(`^Server$`),
	"tailscale.com/tstest/integration":       regexp.MustCompile(`^RunDERPAndSTUN$`),
	"tailscale.com/net/stun/stuntest":        regexp.MustCompile(`^Serve`),
	"github.com/tailscale/wireguard-go/conn": regexp.MustCompile(`^New.*Bind`),
	meshPath:                                 regexp.MustCompile(`^Start$`),
}

const meshPath = "github.com/leonx03/workmate/internal/mesh"

// around names the places in a file that listen beyond this computer without
// Listens or Network before it in the same function, or in the one around it. So
// what one subtest asks does not count for the next. It reads only tests, and
// files that import testing.
func around(name string, src any) (found []string, err error) {
	files := token.NewFileSet()
	f, err := parser.ParseFile(files, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	from := map[string]string{} // the package behind a name
	for _, i := range f.Imports {
		p, _ := strconv.Unquote(i.Path.Value)
		as := path.Base(p)
		if i.Name != nil {
			as = i.Name.Name
		}
		if as == "." && listening[p] != nil {
			found = append(found, fmt.Sprintf("%v: import %s by its name", files.Position(i.Pos()), p))
		}
		from[as] = p
	}
	if from["testing"] != "testing" && !strings.HasSuffix(name, "_test.go") {
		return nil, nil
	}
	// uses gives the package and the name of what is used at n.
	uses := func(n ast.Node) (pkg, name string) {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && from[x.Name] != "" {
				return from[x.Name], n.Sel.Name
			}
			if strings.HasPrefix(n.Sel.Name, "ListenAndServe") { // of an http.Server
				return "net/http", n.Sel.Name
			}
		case *ast.CallExpr:
			if x, ok := n.Fun.(*ast.Ident); ok && f.Name.Name == "mesh" && x.Name == "Start" {
				return meshPath, x.Name
			}
			if x, ok := n.Fun.(*ast.Ident); ok && f.Name.Name == "madeup" {
				return "madeup", x.Name
			}
		}
		return "", ""
	}
	fine := map[ast.Node]bool{}
	var look func(ast.Node, bool)
	look = func(top ast.Node, asked bool) {
		ast.Inspect(top, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				if n != top {
					look(n, asked)
					return false
				}
			case *ast.StarExpr: // only the type of a pointer
				fine[n.X] = true
			case *ast.CallExpr:
				if pkg, _ := uses(n.Fun); (pkg == "net" || pkg == "net/http" || pkg == "crypto/tls") && loopback(n.Args) {
					fine[n.Fun] = true
				}
			}
			pkg, name := uses(n)
			if path.Base(pkg) == "madeup" && (name == "Listens" || name == "Network") {
				asked = true
			}
			if re := listening[pkg]; re != nil && re.MatchString(name) && !fine[n] && !asked {
				found = append(found, fmt.Sprintf("%v: %s.%s", files.Position(n.Pos()), path.Base(pkg), name))
			}
			return true
		})
	}
	for _, d := range f.Decls {
		look(d, false)
	}
	return found, nil
}

// loopback reports whether one of the first two words of a call is an address
// of this computer only, or a socket in a folder.
func loopback(args []ast.Expr) bool {
	return slices.ContainsFunc(args[:min(2, len(args))], func(x ast.Expr) bool {
		if c, ok := x.(*ast.CallExpr); ok && len(c.Args) == 2 { // net.JoinHostPort
			x = c.Args[0]
		}
		for {
			b, ok := x.(*ast.BinaryExpr)
			if !ok {
				break
			}
			x = b.X
		}
		l, ok := x.(*ast.BasicLit)
		if !ok {
			return false
		}
		s, _ := strconv.Unquote(l.Value)
		return s == "unix" || s == "127.0.0.1" || s == "::1" || strings.HasPrefix(s, "127.0.0.1:") || strings.HasPrefix(s, "[::1]:") || strings.HasPrefix(s, "localhost:")
	})
}

// A test that listens on all addresses brings up a window of the firewall on
// each computer with Windows where somebody runs it.
func TestNoTestGoesAroundTheHelper(t *testing.T) {
	read := 0
	err := filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != "../.." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || filepath.Ext(p) != ".go" {
			return nil
		}
		read++
		found, err := around(p, nil)
		for _, x := range found {
			t.Errorf("%s listens on more than this computer. Use 127.0.0.1, or call madeup.Listens(t) or madeup.Network first", x)
		}
		return err
	})
	if err != nil || read < 50 {
		t.Fatal(read, err)
	}
}

func TestFindsWhoGoesAroundIt(t *testing.T) {
	for _, x := range []struct {
		imports, body string
		found         int
	}{
		{`"net"`, `net.Listen("tcp", ":0")`, 1},
		{`"net"`, `net.Listen("tcp", "0.0.0.0:0")`, 1},
		{`"net"`, `net.Listen("tcp", addr)`, 1},
		{`"net"`, `net.ListenPacket("udp", ":0")`, 1},
		{`"net"`, `net.ListenUDP("udp", nil)`, 1},
		{`"net"`, `var c net.ListenConfig; c.Listen(ctx, "tcp", ":0")`, 1},
		{`"net"`, `listen := net.Listen; listen("tcp", ":0")`, 1},
		{`n "net"`, `n.Listen("tcp", ":0")`, 1},
		{`"net/http"`, `http.ListenAndServe(":8080", nil)`, 1},
		{`"net/http"`, `(&http.Server{}).ListenAndServe()`, 1},
		{`"tailscale.com/tsnet"`, `n := &tsnet.Server{}; n.Start()`, 1},
		{`"tailscale.com/tstest/integration"`, `integration.RunDERPAndSTUN(t, nil, "127.0.0.1")`, 1},
		{`"github.com/leonx03/workmate/internal/mesh"`, `mesh.Start(t.Context(), "", "", nil)`, 1},
		{`. "net"`, `Listen("tcp", ":0")`, 1},
		{`"net"; "github.com/leonx03/workmate/internal/madeup"`, `net.Listen("tcp", ":0"); madeup.Listens(t)`, 1},
		{`"net"; "github.com/leonx03/workmate/internal/madeup"`, `t.Run("a", func(t *testing.T) { madeup.Listens(t) }); t.Run("b", func(t *testing.T) { net.Listen("tcp", ":0") })`, 1},

		{`"net"; "github.com/leonx03/workmate/internal/madeup"`, `madeup.Listens(t); net.Listen("tcp", ":0")`, 0},
		{`"net"; "github.com/leonx03/workmate/internal/madeup"`, `madeup.Listens(t); t.Run("a", func(t *testing.T) { net.Listen("tcp", ":0") })`, 0},
		{`"tailscale.com/tsnet"; "github.com/leonx03/workmate/internal/madeup"`, `madeup.Network(t, "127.0.0.1", false); _ = &tsnet.Server{}`, 0},
		{`"tailscale.com/tsnet"`, `var n *tsnet.Server; _ = n`, 0},
		{`"net"`, `net.Listen("tcp", "127.0.0.1:0")`, 0},
		{`"net"`, `net.Listen("tcp", "[::1]:0")`, 0},
		{`"net"`, `net.Listen("tcp", "127.0.0.1:"+port)`, 0},
		{`"net"`, `net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))`, 0},
		{`"net"`, `net.Listen("unix", path)`, 0},
		{`"net/http/httptest"`, `httptest.NewServer(nil)`, 0},
	} {
		found, err := around("x_test.go", fmt.Sprintf("package x\nimport (\"testing\"; %s)\nfunc TestX(t *testing.T) { %s }", x.imports, x.body))
		if err != nil || len(found) != x.found {
			t.Errorf("%s: %v %v", x.body, found, err)
		}
	}
	helper := "package x\nimport \"net\"\nfunc listen() { net.Listen(\"tcp\", \":0\") }"
	for name, want := range map[string]int{"x_test.go": 1, "x.go": 0} {
		if found, err := around(name, helper); err != nil || len(found) != want {
			t.Errorf("a file %s without testing: %v %v", name, found, err)
		}
	}
	found, err := around("x_test.go", "package mesh\nimport \"testing\"\nfunc TestX(t *testing.T) { Start(t.Context(), \"\", \"\", nil) }")
	if err != nil || len(found) != 1 {
		t.Errorf("in the package itself: %v %v", found, err)
	}
}
