// A made-up agent: it writes numbered lines, says what it got, asks for rights and starts programs.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/tailscale/go-winio"

	"trial254/wire"
)

var (
	every = flag.Duration("every", time.Millisecond, "time between lines; 0 is as fast as it can")
	asks  = flag.Int("asks", 0, "ask for a right at each so many lines")
	long  = flag.Int("long", 0, "one line of this many bytes, at line 50")
	kids  = flag.Int("kids", 0, "programs to start, each in the one before")
	link  = flag.String("link", "", "a program of the agent tries this pipe")
	echo  = flag.Bool("echo", false, "only give back what comes in")
	bulk  = flag.Int("bulk", 0, "write this many bytes in lines of 1000 and stop")

	mu sync.Mutex
	n  int

	halted bool // no new lines of its own after "stopped"
)

func out(l wire.Line) {
	mu.Lock()
	defer mu.Unlock()
	if halted && (l.K == "tick" || l.K == "ask") {
		return
	}
	halted = halted || l.K == "stopped"
	n++
	l.N = n
	os.Stdout.Write(l.Bytes())
}

func main() {
	flag.Parse()
	if *echo {
		io.Copy(os.Stdout, os.Stdin)
		return
	}
	if *bulk > 0 {
		l := []byte(strings.Repeat("x", 999) + "\n")
		for i := 0; i < *bulk; i += len(l) {
			os.Stdout.Write(l)
		}
		return
	}
	me, _ := os.Executable()
	if *kids > 0 {
		c := exec.Command(me, "-kids", string(rune('0'+*kids-1)), "-every", "1h")
		o, _ := c.StdoutPipe()
		c.Start()
		pids := []int{c.Process.Pid}
		if *kids > 1 {
			b, _ := bufio.NewReader(o).ReadBytes('\n')
			l, _ := wire.Parse(b)
			pids = append(pids, l.Pids...)
		}
		out(wire.Line{K: "kids", Pids: pids})
	}
	if *link != "" {
		out(wire.Line{K: "tried", Said: try(*link)})
	}
	var asked sync.Map
	stop := make(chan struct{})
	go func() {
		in := bufio.NewReaderSize(os.Stdin, 64<<10)
		for {
			b, err := in.ReadBytes('\n')
			if err != nil {
				if *every == time.Hour { // a program that an agent started
					select {}
				}
				os.Exit(0)
			}
			l, err := wire.Parse(b)
			switch {
			case err != nil:
				out(wire.Line{K: "bad", Said: err.Error()})
			case l.K == "answer":
				at, _ := asked.Load(l.ID)
				ms := int64(-1)
				if t, ok := at.(time.Time); ok {
					ms = time.Since(t).Milliseconds()
				}
				out(wire.Line{K: "answered", Seq: l.Seq, ID: l.ID, OK: l.OK, MS: ms})
			case l.K == "stop":
				close(stop)
				out(wire.Line{K: "stopped", Seq: l.Seq})
			case l.K == "bye": // all questions are answered by now
				out(wire.Line{K: "end", Seq: l.Seq})
			default:
				out(wire.Line{K: "got", Seq: l.Seq})
			}
		}
	}()
	pad := strings.Repeat("p", 200)
	for i := 1; ; i++ {
		select {
		case <-stop:
			select {}
		default:
		}
		l := wire.Line{K: "tick", Pad: pad}
		if i%500 == 0 {
			l.Pad = strings.Repeat("L", 1<<20)
		}
		if i == 50 && *long > 0 {
			l.Pad = strings.Repeat("G", *long)
		}
		if *asks > 0 && i%*asks == 0 {
			asked.Store(i, time.Now())
			l = wire.Line{K: "ask", ID: i}
		}
		out(l)
		if *every > 0 {
			time.Sleep(*every)
		}
	}
}

// try links as if it were the app, to answer a question itself.
func try(name string) string {
	t := time.Second
	raw, err := winio.DialPipe(name, &t)
	if err != nil {
		return "no link: " + err.Error()
	}
	c := &wire.Conn{ReadWriteCloser: raw}
	defer c.Close()
	c.JSON(wire.Hello, wire.HelloMsg{Proto: 1, Build: "intruder"})
	kind, p, err := wire.Read(c)
	if kind == wire.Refused {
		var why string
		json.Unmarshal(p, &why)
		return "refused: " + why
	}
	if err != nil {
		return "closed: " + err.Error()
	}
	return "LET IN"
}
