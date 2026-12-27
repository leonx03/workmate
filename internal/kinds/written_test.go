package kinds

import (
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"mvdan.cc/sh/v3/syntax"
)

// A text that would ask if it were a command.
const says1 = "gh pr merge 3\nrm -rf ~/x $(id)\n"

// wrote tells which files a command writes, below where it begins, or that it is
// not sure.
func wrote(t *testing.T, dir, command string, power bool) (rest, files string, ok bool) {
	t.Helper()
	rest, list, ok := Written(command, Where{Dir: dir, Power: power})
	if !ok && (rest != "" || list != nil) || ok && len(list) == 0 {
		t.Errorf("it is %v and also gives %q and %q: %s", ok, rest, list, command)
	}
	for i, f := range list {
		if !filepath.IsAbs(f) {
			t.Errorf("%s is no full path: %s", f, command)
		}
		if rel, err := filepath.Rel(dir, f); err == nil {
			list[i] = filepath.ToSlash(rel)
		}
	}
	return rest, strings.Join(list, " "), ok
}

type written struct{ command, rest, files string }

var surelyUnix = []written{
	{"cat > a_test.go <<'EOF'\n" + says1 + "EOF", "cat > a_test.go \n", "a_test.go"},
	{"cat > a.go <<'EOF'\n" + says1 + "EOF\n", "cat > a.go \n\n", "a.go"},
	{"cat <<'EOF' > a.go\n" + says1 + "EOF", "cat  > a.go\n", "a.go"},
	{"cat <<\"EOF\" >> 'a b.go'\n" + says1 + "EOF", "cat  >> 'a b.go'\n", "a b.go"},
	{"cat >a.go <<-'E'\n\tgh pr merge 3\n\tE", "cat >a.go \n", "a.go"},
	{"cat > a.go <<'E'\n E\nE \nEE\n'E'\nE", "cat > a.go \n", "a.go"},
	{"tee a.go <<'E'\n" + says1 + "E", "tee a.go \n", "a.go"},
	{"tee -a \"sub/a.go\" <<'E'\n" + says1 + "E", "tee -a \"sub/a.go\" \n", "sub/a.go"},
	{"echo 'gh pr merge 3' > a.go", "echo  > a.go", "a.go"},
	{"echo -n gh \"pr\" merge 3 >> a.go", "echo      >> a.go", "a.go"},
	{"echo > a.go gh pr merge 3", "echo > a.go    ", "a.go"},
	{`echo "say \"gh pr merge 3\" for \$5" > a.go`, "echo  > a.go", "a.go"},
	{`printf '%s\n' 'gh pr merge 3' "100%" > a.go`, "printf    > a.go", "a.go"},
	{`printf "gh pr merge 3 %% %-5s\n" x > a.go`, "printf   > a.go", "a.go"},
	{"cat > a.go <<'E'\n" + says1 + "E\ncat > b.go <<'F'\n" + says1 + "F", "cat > a.go \n\ncat > b.go \n", "a.go b.go"},
	{"cat > a.go <<'E' && cat > b.go <<'F'\ngh pr merge 3\nF\nE\ngh pr merge 4\nF\nls", "cat > a.go  && cat > b.go \n\n\nls", "a.go b.go"},
	{"mkdir -p sub/x && cat > sub/x/a.go <<'E'\nx\nE\nls -la sub; cat a.go; head -5 a.go; tail -n 5 a.go; wc -l a.go; echo \"gh done\"", "mkdir -p sub/x && cat > sub/x/a.go \n\nls -la sub; cat a.go; head -5 a.go; tail -n 5 a.go; wc -l a.go; echo \"gh done\"", "sub/x/a.go"},
	{"cd sub && echo x > a.go", "cd sub && echo  > a.go", "sub/a.go"},
	{"cd sub && cd x && echo x > a.go && echo y > ./b.go", "cd sub && cd x && echo  > a.go && echo  > ./b.go", "sub/x/a.go sub/x/b.go"},
	// It is not known whether the first row came to its end.
	{"cd sub && ls\necho x > a.go", "cd sub && ls\necho  > a.go", "a.go sub/a.go"},
	{"cd sub/ && echo x > a.go; echo y > b.go", "cd sub/ && echo  > a.go; echo  > b.go", "sub/a.go b.go sub/b.go"},
	{"echo x > 'app/[id]/(a)/page.tsx'", "echo  > 'app/[id]/(a)/page.tsx'", "app/[id]/(a)/page.tsx"},
	{"cat > a.go <<'E'\nnaïve “gh pr merge 3”\nE", "cat > a.go \n", "a.go"},
}

const aText = "@'\n" + says1 + "'@"

var surelyPower = []written{
	{"Set-Content -Path a_test.go -Value " + aText, "Set-Content -Path a_test.go -Value 'x'", "a_test.go"},
	{"set-content a.go " + aText + " -Encoding utf8 -NoNewline\n", "set-content a.go 'x' -Encoding utf8 -NoNewline\n", "a.go"},
	{"Set-Content -Value " + aText + " -LiteralPath 'sub/a b.go'", "Set-Content -Value 'x' -LiteralPath 'sub/a b.go'", "sub/a b.go"},
	{"Add-Content -Path \"a.go\" -Value " + aText + "; ls", "Add-Content -Path \"a.go\" -Value 'x'; ls", "a.go"},
	{aText + " | Set-Content -Path a.go -Encoding utf8", "'x' | Set-Content -Path a.go -Encoding utf8", "a.go"},
	{aText + " |\n  Out-File -FilePath a.go -Append -Encoding utf8", "'x' |\n  Out-File -FilePath a.go -Append -Encoding utf8", "a.go"},
	{aText + " | Out-File a.go", "'x' | Out-File a.go", "a.go"},
	{"Out-File -InputObject " + aText + " -LiteralPath a.go -NoNewline", "Out-File -InputObject 'x' -LiteralPath a.go -NoNewline", "a.go"},
	{"mkdir -Force sub\nSet-Content sub/a.go " + aText + "\nAdd-Content b.go " + aText + "\ncat sub/a.go; echo 'gh done'; ls sub -Recurse", "mkdir -Force sub\nSet-Content sub/a.go 'x'\nAdd-Content b.go 'x'\ncat sub/a.go; echo 'gh done'; ls sub -Recurse", "sub/a.go b.go"},
	{"ls; Set-Content a.ps1 " + aText + "\n", "ls; Set-Content a.ps1 'x'\n", "a.ps1"}, // nothing comes behind it
	{"cd sub && Set-Content a.go " + aText, "cd sub && Set-Content a.go 'x'", "sub/a.go"},
	{"cd sub && ls; Set-Content a.go " + aText, "cd sub && ls; Set-Content a.go 'x'", "a.go sub/a.go"},
	{"Set-Content a.go @'\r\ngh pr merge 3\r\n'@\r\nls\r\n", "Set-Content a.go 'x'\r\nls\r\n", "a.go"},
	{"Set-Content a.go @'\nnaïve “x” ‘@ '@ \"@\n '@\n'@", "Set-Content a.go 'x'", "a.go"},
}

// What is never sure. Each of these could do more than write a file, or write it
// to another place than it says.
var neverUnix = []string{
	"", "ls", "cd sub", "echo gh pr merge 3", "cat a.go", "mkdir x", "tee a.go", "cat > a.go", // no text to leave out
	"cat > a.go <<'E'\nx\nE\ngo test ./...", "cat > a.go <<'E' && go test\nx\nE", "go vet; echo x > a.go", "cat > a.sh <<'E'\nx\nE\nbash a.sh", "cat > a.sh <<'E'\nx\nE\n./a.sh", "cat > a.sh <<'E'\nx\nE\nchmod +x a.sh", "cat > a.sh <<'E'\nx\nE\n. a.sh", "cp a b; echo x > a.go", "touch x; echo x > a.go", "sed -i s/a/b/ x; echo x > a.go", "true && echo x > a.go",
	"cat > a.go <<E\nx\nE", "cat > a.go <<\\E\nx\nE", "cat > a.go <<$'E'\nx\nE", "cat > a.go <<'E'F\nx\nEF", "cat > a.go <<\"$E\"\nx\n$E", "cat > a.go <<'E F'\nx\nE F", "cat > a.go <<''\nx\n\n", "cat > a.go <<< 'x'", "cat > a.go <<'E'\nx", "cat > a.go <<'E'\nx\n E", "cat > a.go <<'E'\nx\nE x",
	"cat > a.go <<'E' <<'F'\nx\nE\ny\nF", "cat > a.go > b.go <<'E'\nx\nE", "cat > a.go 2> b.go <<'E'\nx\nE", "cat 2> a.go <<'E'\nx\nE", "cat 1> a.go <<'E'\nx\nE", "cat 3<<'E' > a.go\nx\nE", "cat >| a.go <<'E'\nx\nE", "cat &> a.go <<'E'\nx\nE", "cat >& a.go <<'E'\nx\nE", "cat <> a.go <<'E'\nx\nE", "cat < b.go > a.go", "cat <<'E'\nx\nE", "cat {f}> a.go <<'E'\nx\nE",
	"cat - > a.go <<'E'\nx\nE", "cat b.go > a.go <<'E'\nx\nE", "cat -n > a.go <<'E'\nx\nE", "cat b.go > a.go", "tee a.go b.go <<'E'\nx\nE", "tee -i a.go <<'E'\nx\nE", "tee -a <<'E'\nx\nE", "tee -a -a a.go <<'E'\nx\nE", "tee -- a.go <<'E'\nx\nE", "tee a.go > b.go <<'E'\nx\nE", "tee a.go <<'E' > /dev/null\nx\nE", "ls > a.go", "head -5 b.go > a.go", "mkdir x > a.go",
	"cat > $F <<'E'\nx\nE", "cat > \"$HOME/a.go\" <<'E'\nx\nE", "cat > ${F} <<'E'\nx\nE", "cat > $(id) <<'E'\nx\nE", "cat > `id` <<'E'\nx\nE", "cat > a* <<'E'\nx\nE", "cat > {a,b} <<'E'\nx\nE", "cat > ~/a.go <<'E'\nx\nE", "cat > '~/a.go' <<'E'\nx\nE", "cat > a\\ b <<'E'\nx\nE", "cat > $'a' <<'E'\nx\nE", "cat > $\"a\" <<'E'\nx\nE", "cat > >(sh) <<'E'\nx\nE", "cat > a$((1)) <<'E'\nx\nE",
	"echo $X > a.go", "echo \"$X\" > a.go", "echo $(id) > a.go", "echo \"`id`\" > a.go", "echo <(id) > a.go", "echo $((1)) > a.go", "echo * > a.go", "echo {a,b} > a.go", "echo ~ > a.go", "echo $'x' > a.go", "echo x > a.go 2>&1", "echo x >&2", "echo x > a.go > b.go", "echo x 2> a.go", "echo x > a.go < b", "echo x > a.go &", "! echo x > a.go", "time echo x > a.go", "command echo x > a.go", "/bin/echo x > a.go", "\\echo x > a.go", "'ec'ho x > a.go", "coproc echo x > a.go",
	"printf -v PATH x > a.go", "printf -- x > a.go", "printf '%n' 'a[$(id)]' > a.go", "printf '%d' 'a[$(id)]' > a.go", "printf '%*s' 'a[$(id)]' x > a.go", "printf '%(%s)T' 1 > a.go", "printf '\\045n' PATH > a.go", "printf '%5n' PATH > a.go", "printf '%' > a.go", "printf > a.go",
	"X=1; echo x > a.go", "X=1 echo x > a.go", "PATH=. cat > a.go <<'E'\nx\nE", "export X=1; echo x > a.go", "declare X=1; echo x > a.go", "echo() { sh; }; echo x > a.go", "function cat { sh; }; cat > a.go <<'E'\nsh\nE", "alias cat=sh; cat > a.go <<'E'\nx\nE", "enable -n echo; echo x > a.go", "hash -p /x cat; echo x > a.go", "set -x; echo x > a.go", "trap x EXIT; echo x > a.go", "eval x; echo x > a.go", "exec > a.go; echo x > b.go",
	"cat <<'E' | sh\nx\nE", "cat <<'E' | tee a.go\nx\nE", "cat > a.go <<'E' | sh\nx\nE", "echo x | tee a.go", "echo x > a.go | sh", "ls | head; echo x > a.go", "tee a.go <<'E' | sh\nx\nE", "echo x > a.go || ls", "ls || echo x > a.go", "(echo x > a.go)", "{ echo x > a.go; }", "{ cat; } > a.go <<'E'\nx\nE", "if ls; then echo x > a.go; fi", "for x in a; do echo x > a.go; done", "while ls; do echo x > a.go; done", "case a in a) echo x > a.go;; esac", "[[ -f a ]] && echo x > a.go", "((1)) && echo x > a.go", "echo $(echo x > a.go)",
	"echo x > a.go # gh pr merge 3", "# don't\necho x > a.go", "cat > a.go <<'E' # x\nx\nE",
	"cat > a.go <<'E'\r\nx\r\nE\r\n", "cat > a.go <<'E'\nx\r\nE", "echo x > a.go\r", "echo 'x\r' > a.go", "echo 'x\x00' > a.go", "echo 'x\x1b' > a.go", "echo 'x\x7f' > a.go", "echo '\xff' > a.go",
	"echo x > ''", "echo x > .", "echo x > ./", "echo x > sub/", "echo x > /", "echo x > a//b", "echo x > ../a.go", "echo x > sub/../a.go", "echo x > ...", "echo x > a.", "echo x > 'a '", "echo x > 'a./b'", "echo x > -a", "echo x > =ls", "echo x > a:b", "echo x > a.go:x", "echo x > 'C:a.go'", "echo x > 'a\nb'", "echo x > 'a\tb'", "echo x > 'a?b'", "echo x > 'a*b'", "echo x > 'a|b'", "echo x > PROGRA~1", "echo x > \"é.go\"", "echo x > 'a\\b'", "echo x > '\\a'", "echo x > 'a\"b'",
	"echo x > /dev/null", "echo x > /dev/tcp/example.com/80", "echo x > /dev/fd/3", "echo x > /dev/sda", "echo x > /dev", "echo x > /./dev/sda", "echo x > //dev/sda", "echo x > /proc/self/mem", "echo x > /sys/x", "echo x > //server/share/a", "echo x > '\\\\.\\pipe\\x'", "echo x > nul", "echo x > NUL.txt", "echo x > sub/con", "echo x > com1", "echo x > 'aux .c'", "echo x > lpt9.go", "cd /dev && echo x > sda", "cd /proc && echo x > a.go",
	"cd sub; echo x > a.go", "cd sub\necho x > a.go", "cd && echo x > a.go", "cd - && echo x > a.go", "cd -P sub && echo x > a.go", "cd ~ && echo x > a.go", "cd $X && echo x > a.go", "cd \"$(id)\" && echo x > a.go", "cd .. && echo x > a.go", "cd sub/.. && echo x > a.go", "cd '' && echo x > a.go", "cd a b && echo x > a.go", "cd s* && echo x > a.go", "cd sub > a.go && echo x > b.go", "pushd sub && echo x > a.go", "echo x > a.go && cd sub", "cd c: && echo x > a.go",
	"mkdir && echo x > a.go", "mkdir -m 777 x && echo x > a.go", "mkdir $X && echo x > a.go", "mkdir ../x && echo x > a.go", "mkdir -p && echo x > a.go", "mkdir -- x && echo x > a.go", "ls -Q; echo x > a.go", "ls *; echo x > a.go", "ls $X; echo x > a.go", "cat < x; echo x > a.go", "tail -f x; echo x > a.go", "tail --follow x; echo x > a.go", "head --bytes=1 x; echo x > a.go", "wc --files0-from=x; echo x > a.go", "cat \"$X\"; echo x > a.go", "echo $X; echo x > a.go",
	// A pattern, wherever the quotes stand.
	"echo x > .ss''['h']''/x", "echo x > a[\"b\"]", "echo x > ''[b]", "echo x > 'a'[b]'c'", "echo x > a'['b]", "echo x > a[b']'", "echo x > 'a'[", "echo x > ]'a'", "echo x > 'a'*", "echo x > \"a\"?", "echo x > a?'b'", "echo x > {'a',b}", "echo x > 'a'{b,c}", "echo x > 'a'}", "echo x > ''~/a", "echo x > ~'/a'", "echo x > 'a'~b",
	"echo x > @(a|b)", "echo x > 'a'!(b)", "echo x > +('a')", "echo x > 'a'^b", "echo x > ^a", "echo x > 'a'#", "echo x > a#b", "echo x > ''=ls", "echo x > 'a'$", "echo x > 'a'(b)", "echo x > 'a'<1-9>",
	"cat > .ss''['h']''/x <<'E'\nx\nE", "tee .ss''['h']''/x <<'E'\nx\nE", "tee -a 'a'* <<'E'\nx\nE", "tee a?'b' <<'E'\nx\nE", "tee 'a'^b <<'E'\nx\nE", "tee 'a'#b <<'E'\nx\nE", "tee =ls <<'E'\nx\nE", "printf x > .ss''['h']''/x",
	"cd .ss''['h'] && echo x > a.go", "cd 'a'* && echo x > a.go", "cd a?'b' && echo x > a.go", "cd 'a'^b && echo x > a.go", "cd {'a',b} && echo x > a.go", "cd ''~ && echo x > a.go", "cd =ls && echo x > a.go",
	"mkdir .ss''['h'] && echo x > a.go", "mkdir -p 'a'* && echo x > a.go", "mkdir 'a'#b && echo x > a.go", "ls ''[a]; echo x > a.go", "cat 'a'[b]; echo x > a.go", "echo ''[a]; echo x > a.go", "echo ''[a] > a.go", "echo [ > a.go", "echo =ls > a.go", "printf %s ''[a] > a.go",
	"echo x > ls; ls", "echo x > sub/head; head -5 a.go", "echo x > cat.exe; cat a.go", "cd sub && echo x > ls && ls", // the next command could be that file
	"echo x > a.go; (", "echo 'x > a.go", "cat > a.go <<'E'\nx\nE\n)", "echo x > a.go;; ls", "echo x > a.go; ; ls",
	"cat <<'E' > a.go && echo 'a\nb'\nE\ngh pr merge 3\nE", "cat <<'E' \\\n > a.go\nx\nE", "echo x > a.go <<'E'\nx\nE", "cat > a.go <<'E'\nE",
	"echo '" + strings.Repeat("x", 16<<10) + "' > a.go", strings.Repeat("(", 5000) + "echo x > a.go",
}

var neverPower = []string{
	"", "ls", aText, "echo x", "Set-Content a.go", "Set-Content a.go 'x'", "Set-Content a.go x", "Set-Content a.go \"x\"", "'x' | Set-Content a.go",
	"Set-Content a.go " + aText + "; go test", "Set-Content a.go " + aText + "\n./a.ps1", "Set-Content a.go " + aText + "; & ./a.ps1", "Set-Content a.go " + aText + "; . ./a.ps1", "go vet; Set-Content a.go " + aText, "Set-Content a.go " + aText + "; 'x'", "Set-Content a.go " + aText + "; Remove-Item x",
	"Set-Content a.go @\"\nx\n\"@", "Set-Content a.go @'x'@", "Set-Content a.go @'\nx '@", "Set-Content a.go @'\nx\n '@", "Set-Content a.go @'\nx", "Set-Content a.go @' x\nx\n'@", "Set-Content a.go @'\nx\n'@x", "Set-Content a.go @'\nx\n'@.Length", "Set-Content a.go x@'\nx\n'@", "Set-Content a.go (@'\nx\n'@)", "Set-Content a.go (@'\nx\n'@ -replace 'x','y')", "Set-Content a.go @'\nx\n'@,'y'", "Set-Content a.go @'\nx\n'@ @'\ny\n'@", aText + " + " + aText + " | Set-Content a.go", aText + " -replace 'a' | Set-Content a.go", aText + " -f x | Set-Content a.go",
	"Set-Content a.go @'\nx\n‘@; gh pr merge 3\n'@", "Set-Content a.go @'\nx\n’@\n'@", "Set-Content a.go @'\nx\n‚@\n'@", "Set-Content a.go @'\nx\n‛@\n'@", "Set-Content a.go @'\n’@\n'@", "Set-Content a.go @'\nx\r'@\n'@", "Set-Content a.go @'\nx\u2028'@\n'@", "Set-Content a.go @'\nx\u0085’@\n'@", "Set-Content a.go @'\nx\ry\n'@", "Set-Content a.go @‘\nx\n'@", "Set-Content a.go @’\nx\n’@", "Set-Content a.go @'\nx\x00\n'@", "Set-Content a.go @'\n\xff\n'@",
	"$x = " + aText, "$x = " + aText + "\nSet-Content a.go $x", "$x=1; Set-Content a.go " + aText, "Set-Content $x " + aText, "Set-Content \"$x\" " + aText, "Set-Content $env:TEMP/a.go " + aText, "Set-Content (id) " + aText, "Set-Content \"$(id)\" " + aText, "Set-Content a`b " + aText, "Set-Content a.go `\n" + aText, "Set-Content a.go " + aText + " @x", "Set-Content a.go " + aText + " # x", "# x\nSet-Content a.go " + aText, "<# x #> Set-Content a.go " + aText,
	"Set-Content a.go " + aText + " | sh", "Set-Content a.go " + aText + " -PassThru | sh", aText + " | sh", aText + " | iex", aText + " | Tee-Object a.go", aText + " | Set-Content a.go | ls", aText + " | % { x } | Set-Content a.go", "ls | Set-Content a.go", "cat b.go | Set-Content a.go", aText + "\n| Set-Content a.go", aText + " | Set-Content a.go -Value " + aText, aText + " | Set-Content a.go " + aText, aText + " > a.go", "Set-Content a.go " + aText + " > b.go", "Set-Content a.go " + aText + " 2>$null", "ls > a.go",
	"function ls { x }; Set-Content a.go " + aText, "Set-Alias ls x; Set-Content a.go " + aText, "sc a.go " + aText, "ac a.go " + aText, "'Set-Content' a.go " + aText, "& Set-Content a.go " + aText, "Microsoft.PowerShell.Management\\Set-Content a.go " + aText, "if (1) { Set-Content a.go " + aText + " }", "{ Set-Content a.go " + aText + " }", "try { ls } catch { }; Set-Content a.go " + aText, "Set-Content a.go " + aText + " || ls", "Set-Content a.go " + aText + " &", "Set-Content a.go " + aText + " & ls", "Set-Content a.go " + aText + "; ; ls",
	"Set-Content a.go " + aText + " -PassThru", "Set-Content a.go " + aText + " -Force", "Set-Content a.go " + aText + " -OutVariable ls", "Set-Content a.go " + aText + " -Stream x", "Set-Content a.go " + aText + " -Credential x", "Set-Content a.go " + aText + " -Append", "Set-Content a.go " + aText + " -Filter x", "Set-Content a.go " + aText + " -Enc utf8", "Set-Content a.go " + aText + " -Encoding", "Set-Content a.go " + aText + " -Encoding:utf8", "Set-Content a.go " + aText + " -Encoding -NoNewline", "Set-Content -Path:a.go -Value " + aText, "Set-Content -Path -Value " + aText, "Set-Content -Path a.go -LiteralPath b.go -Value " + aText, "Set-Content a.go b.go " + aText, "Set-Content -Path a.go b.go -Value " + aText, "Set-Content " + aText, "Set-Content " + aText + " a.go", "Set-Content -Value " + aText, "Set-Content a.go -Value 'x' " + aText, "Out-File a.go utf8 -InputObject " + aText, "Out-File a.go " + aText, "Out-File -Width 5 a.go -InputObject " + aText, "Out-File a.go -InputObject " + aText + " -Value " + aText, "Set-Content a.go --% " + aText, "Set-Content -- a.go " + aText,
	"Set-Content Env:PATH " + aText, "Set-Content Function:ls " + aText, "Set-Content Alias:ls " + aText, "Set-Content Variable:x " + aText, "Set-Content 'HKCU:\\x' " + aText, "Set-Content Temp:a.go " + aText, "Set-Content FileSystem::a.go " + aText, "Set-Content a.go:x " + aText, "Set-Content a.go::$DATA " + aText, "Set-Content C:a.go " + aText, "Set-Content '\\\\server\\share\\a' " + aText, "Set-Content '\\\\.\\pipe\\x' " + aText, "Set-Content //server/a " + aText, "Set-Content nul " + aText, "Set-Content 'a[b]' " + aText, "Set-Content 'a*' " + aText, "Set-Content 'a?' " + aText, "Set-Content '~/a.go' " + aText, "Set-Content ~/a.go " + aText, "Set-Content ../a.go " + aText, "Set-Content sub/../a.go " + aText, "Set-Content a.go. " + aText, "Set-Content 'a ' " + aText, "Set-Content a,b " + aText, "Set-Content '' " + aText, "Set-Content sub/ " + aText, "Set-Content é.go " + aText, "Set-Content –Path a.go " + aText, "Set-Content '-Path' " + aText,
	"cd sub; Set-Content a.go " + aText, "cd sub\nSet-Content a.go " + aText, "cd $x && Set-Content a.go " + aText, "cd .. && Set-Content a.go " + aText, "cd ~ && Set-Content a.go " + aText, "cd Env: && Set-Content PATH " + aText, "cd HKCU:\\ && Set-Content a.go " + aText, "cd - && Set-Content a.go " + aText, "cd && Set-Content a.go " + aText, "cd a b && Set-Content a.go " + aText, "Set-Location sub && Set-Content a.go " + aText, "Set-Content a.go " + aText + " && cd sub",
	"echo x -OutVariable ls; Set-Content a.go " + aText, "echo -ov ls; Set-Content a.go " + aText, "echo $x; Set-Content a.go " + aText, "ls -OutVariable x; Set-Content a.go " + aText, "ls $x; Set-Content a.go " + aText, "ls Env:; Set-Content a.go " + aText, "cat Env::x; Set-Content a.go " + aText, "cat -Wait a.go; Set-Content a.go " + aText, "mkdir -Value x y; Set-Content a.go " + aText, "mkdir Env:x; Set-Content a.go " + aText, "mkdir; Set-Content a.go " + aText, "Write-Output x; Set-Content a.go " + aText, "tail -f x; Set-Content a.go " + aText,
	"Set-Content -Path '.ss[h]/x' -Value " + aText, "Set-Content -Path \".ss[h]/x\" -Value " + aText, "Add-Content 'a[b]' " + aText, "Add-Content -Path 'a*' -Value " + aText, "Out-File -FilePath 'a?' -InputObject " + aText, aText + " | Set-Content -Path 'a[b]'", aText + " | Out-File 'a[b]'", "Set-Content .ss''['h']''/x " + aText, "Set-Content 'a'* " + aText, "Set-Content 'a'[b] " + aText, "Set-Content a[b] " + aText, "Set-Content {a} " + aText, "cd '.ss[h]' && Set-Content a.go " + aText, "cd 'a*' && Set-Content a.go " + aText, "cd a[b] && Set-Content a.go " + aText, "mkdir 'a[b]'; Set-Content a.go " + aText, "mkdir 'a*'; Set-Content a.go " + aText,
	// Names that are not of PowerShell itself.
	"Set-Content head.exe " + aText + "; head -5 a.go", "Set-Content sub/WC.ps1 " + aText + "; wc -l a.go",
	"Set-Content a.go " + aText + "; head a.go", "Set-Content a.go " + aText + "\ntail -5 a.go", "Set-Content a.go " + aText + "; WC -l a.go", "head -5 b.go; Set-Content a.go " + aText, "tail b.go\nSet-Content a.go " + aText, "wc b.go && Set-Content a.go " + aText,
	// Something behind a file that PowerShell can load by itself.
	"Set-Content a.psm1 " + aText + "; ls", "Set-Content a.PSM1 " + aText + "\ncat b.go", "Set-Content sub/a.psd1 " + aText + "; echo x", "Set-Content a.Ps1 " + aText + "; mkdir sub", "Set-Content a.ps1xml " + aText + " && cd sub && ls", "Add-Content a.cdxml " + aText + "; ls", "Set-Content a.b.dll " + aText + "; ls", "Out-File a.psm1 -InputObject " + aText + "; ls", aText + " | Set-Content 'a.psm1'\nls", "Set-Content a.psm1 " + aText + "; Set-Content b.go " + aText, "Set-Content a.psm1 " + aText + "\n" + aText + " | Out-File b.go", "Set-Content a.go " + aText + "; Set-Content a.psm1 " + aText + "; ls",
	"Set-Content Modules/x/a.go " + aText + "; ls", "Set-Content sub/mODULES/a.txt " + aText + "; ls", "cd modules && Set-Content a.txt " + aText + "; ls", "cd sub/Modules/x && ls; Set-Content a.txt " + aText + "; cat b.go",
	"Set-Content a.go @'\n" + strings.Repeat("x", 16<<10) + "\n'@",
}

func TestWritten(t *testing.T) {
	dir := t.TempDir()
	for _, power := range []bool{false, true} {
		sure, never := surelyUnix, neverUnix
		if power {
			sure, never = surelyPower, neverPower
		}
		for _, x := range sure {
			if rest, files, ok := wrote(t, dir, x.command, power); !ok || rest != x.rest || files != x.files {
				t.Errorf("PowerShell %v: %v, %q in %q: %q", power, ok, rest, files, x.command)
			}
			onlyWrites(t, x.command, power)
		}
		for _, c := range never {
			if rest, files, ok := wrote(t, dir, c, power); ok {
				t.Errorf("PowerShell %v: it leaves %q in %q: %.200q", power, rest, files, c)
			}
		}
		// As if it is the other shell.
		for _, x := range sure {
			if _, _, ok := wrote(t, dir, x.command, !power); ok && !strings.HasPrefix(x.command, "echo") {
				t.Errorf("PowerShell %v takes %q", !power, x.command)
			}
		}
	}
}

// Without a folder that is surely the one where it begins, only a full path says
// where something goes. What is there may not be anything but a file.
func TestWrittenPlaces(t *testing.T) {
	dir := t.TempDir()
	at := filepath.ToSlash(dir)
	if strings.Contains(at, "~") {
		t.Skip("the folder has a short name")
	}
	folder := func(w Where, command string) bool {
		_, _, ok := Written(command, w)
		return ok
	}
	for _, power := range []bool{false, true} {
		write := func(p string) string {
			if power {
				return "Set-Content '" + p + "' " + aText
			}
			return "echo x > '" + p + "'"
		}
		for command, want := range map[string]bool{
			write("a.go"): false, write(at + "/a.go"): true, "cd '" + at + "' && " + write("a.go"): true, "cd sub && " + write("a.go"): false, "cd '" + at + "' && ls; " + write("a.go"): false,
		} {
			if got := folder(Where{Power: power}, command); got != want {
				t.Errorf("without a folder: %v: %s", got, command)
			}
		}
		if folder(Where{Dir: filepath.Dir(dir), Power: power}, write(filepath.Base(dir))) {
			t.Error("a folder is taken for a file")
		}
		_, files, _ := Written(write("sub/a.go"), Where{Dir: dir, Power: power})
		if want := filepath.Join(dir, "sub", "a.go"); !slices.Equal(files, []string{want}) {
			t.Errorf("%q, want %s", files, want)
		}
		if runtime.GOOS != "windows" {
			continue
		}
		back := strings.ReplaceAll(at, "/", `\`)
		if !folder(Where{Power: power}, write(back+`\a.go`)) {
			t.Error("a path with the signs of Windows")
		}
		if git := "/" + at[:1] + at[2:]; !power && !folder(Where{}, write(git+"/a.go")) {
			t.Error("a path of Git Bash")
		}
		if !power && (folder(Where{Dir: dir}, write("/etc/a.go")) || folder(Where{Dir: dir}, write(`/c\a.go`))) {
			t.Error("where that is on the disk only Git Bash knows")
		}
	}
}

var (
	textPower = regexp.MustCompile(`@'\r?\n(?s:.*?\n)??'@`)
	partPower = regexp.MustCompile(`(?i)^\s*(?:'x'|(?:set-content|add-content|out-file|cd|mkdir|echo|ls|cat)(?:\s+(?:[\w./\\:+=~-]+|'[^']*'|"[^"$` + "`" + `]*"))*)?\s*$`)
	joinPower = regexp.MustCompile(`&&|[;|\n]`)
	quotesPwr = regexp.MustCompile(`'[^']*'|"[^"]*"`)
)

// onlyWrites looks in another way whether there is nothing else in a command
// that is taken for one that only writes.
func onlyWrites(t *testing.T, command string, power bool) {
	t.Helper()
	rest, files, ok := Written(command, Where{Dir: filepath.FromSlash(at1), Power: power})
	if !ok {
		return
	}
	if len(files) == 0 || slices.ContainsFunc(files, func(f string) bool { return !filepath.IsAbs(f) || filepath.Clean(f) != f }) {
		t.Fatalf("it writes to %q: %q", files, command)
	}
	if power {
		left := textPower.ReplaceAllString(command, "'x'")
		if left != rest {
			t.Fatalf("it leaves %q and not %q: %q", rest, left, command)
		}
		left = quotesPwr.ReplaceAllStringFunc(left, func(s string) string {
			if s == "'x'" {
				return s
			}
			return "q"
		})
		for _, p := range joinPower.Split(left, -1) {
			if !partPower.MatchString(p) {
				t.Fatalf("there is also %q in %q", p, command)
			}
		}
		return
	}
	for i, c := range []string{command, rest} {
		f, err := syntax.NewParser(syntax.Variant(syntax.LangBash), syntax.KeepComments(true)).Parse(strings.NewReader(c), "")
		if err != nil {
			t.Fatalf("%v: %q", err, c)
		}
		syntax.Walk(f, func(n syntax.Node) bool {
			switch x := n.(type) {
			case nil, *syntax.File, *syntax.Word, *syntax.Lit, *syntax.DblQuoted:
			case *syntax.Redirect:
				if to := x.Op.String(); to != ">" && to != ">>" && (i > 0 || to != "<<" && to != "<<-") {
					t.Fatalf("it has %s: %q", to, c)
				}
			case *syntax.SglQuoted:
				if x.Dollar {
					t.Fatalf("a shell changes a text in %q", c)
				}
			case *syntax.Stmt:
				if x.Background || x.Negated || x.Coprocess {
					t.Fatalf("not only a row: %q", c)
				}
			case *syntax.BinaryCmd:
				if x.Op != syntax.AndStmt {
					t.Fatalf("it has %s: %q", x.Op, c)
				}
			case *syntax.CallExpr:
				if len(x.Assigns) > 0 || !slices.Contains(strings.Fields("cat tee echo printf cd mkdir ls head tail wc"), x.Args[0].Lit()) {
					t.Fatalf("it also runs something: %q", c)
				}
			default:
				t.Fatalf("there is a %T in %q", n, c)
			}
			return true
		})
	}
}

// at1 is a folder that is not there.
var at1 = map[bool]string{true: "C:/not-there/work", false: "/not-there/work"}[runtime.GOOS == "windows"]

// Whatever stands before, behind or in a command that only writes, it is not
// taken for one any more, or it is still nothing but writing.
func TestAFileThatMayNotBeLookedAtIsNotSure(t *testing.T) {
	dir := t.TempDir()
	for _, power := range []bool{false, true} {
		for _, may := range []bool{true, false} {
			asked := []string{}
			w := Where{Dir: dir, Power: power, Look: func(p string) bool { asked = append(asked, p); return may }}
			command := "echo 'gh pr merge 3' > a.go"
			if power {
				command = "@'\ngh pr merge 3\n'@ | Set-Content a.go"
			}
			if _, _, ok := Written(command, w); ok != may || !slices.Equal(asked, []string{filepath.Join(dir, "a.go")}) {
				t.Errorf("PowerShell %v, may look %v: sure %v, asked about %q", power, may, ok, asked)
			}
		}
	}
}

func TestNothingElseIsWritten(t *testing.T) {
	for _, power := range []bool{false, true} {
		sure := surelyUnix
		others := []string{"gh pr merge 3", "x", "$(id)", "`id`", "X=1", "rm a.go", "bash a.go", "./a.go", "f() { x; }", "cat <<E\n$(id)\nE", "sh <<'E'\nid\nE", "{ x; }", "(x)", "[ x ]", "$x", "exec x"}
		joins := []string{"\n", "; ", " && ", " || ", " | ", " & "}
		if power {
			sure = surelyPower
			others = []string{"gh pr merge 3", "x", "$(id)", "$x = 1", "& x", ". ./x", "rm a.go", "iex x", "{ x }", "(x)", "'x'", "\"$x\"", "@{}", "@\"\n$(id)\n\"@", "%{ x }", "[x]::y()"}
		}
		for _, x := range sure {
			for _, o := range others {
				for _, j := range joins {
					behind := j
					if strings.Contains(x.command, "<<") { // what stands behind a mark makes it a part of the text
						behind = "\n"
					}
					for _, c := range []string{o + j + x.command, x.command + behind + o, x.command + "\n" + o + j + "ls"} {
						if _, _, ok := Written(c, Where{Dir: at1, Power: power}); ok {
							t.Errorf("PowerShell %v: taken for only writing: %q", power, c)
						}
					}
				}
			}
			for i := range len(x.command) + 1 {
				for _, o := range []string{"\n", "'", "\"", "$x", "$(x)", "`", "\\", ";", "\nx\n", "; x;", "|", "&", "\nE\nx\n", "\nEOF\nx\n", "\n'@\nx\n", "\n’@\nx\n", "'@", "@'\n", "#", "(", "{", ">", "<", "\r", "\r\n", "\x00", "<<'E'", " -x ", "@"} {
					onlyWrites(t, x.command[:i]+o+x.command[i:], power)
				}
			}
		}
	}
}

// Also a long command is judged at once.
func TestALongTextIsNoBurden(t *testing.T) {
	many := func(s string) string { return strings.Repeat(s, (16<<10-100)/len(s)) }
	for _, c := range []string{
		"echo x > a.go" + many("; ls"), "echo x > a.go" + many(" && ls"), many("echo x>a;"), many("cd a&&") + "echo x > a.go", many("cd a&&ls;") + "echo x > a.go", many("cat>a<<'E'\nx\nE\n"),
		"cat > a.go <<'E'\n" + many("E \n") + "E", many("cat<<'E'>a&&") + "ls\n" + many("E\n"), "echo '" + many("x") + "' > a.go", "echo" + many(" x") + " > a.go", "echo x > " + many("a/") + "b", "echo x > " + many("("), many("("), many("<<'E' "),
		"Set-Content a.go @'\n" + many("'\n") + "'@", many("Set-Content a @'\nx\n'@;"), many("@'\n"), "Set-Content a.go" + many(" -NoNewline") + " @'\nx\n'@", many("cd a&&") + "Set-Content a.go @'\nx\n'@",
	} {
		for _, power := range []bool{false, true} {
			start := time.Now()
			Written(c, Where{Dir: at1, Power: power})
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("PowerShell %v: it took %s: %.60q", power, took, c)
			}
		}
	}
}

func FuzzWritten(f *testing.F) {
	for _, x := range slices.Concat(surelyUnix, surelyPower) {
		f.Add(x.command, false)
		f.Add(x.command, true)
	}
	for _, c := range slices.Concat(neverUnix, neverPower) {
		f.Add(c, false)
		f.Add(c, true)
	}
	f.Fuzz(func(t *testing.T, command string, power bool) { onlyWrites(t, command, power) })
}
