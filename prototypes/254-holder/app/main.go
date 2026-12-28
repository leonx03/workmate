// A made-up app. What it read and how far it read are one record in one file, so that they
// cannot differ, also when it is ended hard.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"

	"trial254/wire"
)

var (
	proto = "1"
	build = "app-A"

	pipe    = flag.String("pipe", "", "")
	holder  = flag.String("holder", "", "started if none answers")
	grace   = flag.String("grace", "5s", "")
	agent   = flag.String("agent", "", "agent and its arguments, with | between")
	file    = flag.String("log", "", "")
	say     = flag.Bool("say", false, "keep sending messages")
	silent  = flag.Bool("silent", false, "do not answer questions")
	halfAt  = flag.Uint64("half", 0, "write only half of this message, then hang")
	cut     = flag.Int("cut", 0, "end within the third message of this run, after so many bytes; negative counts from its end, 1<<30 is all of it")
	finish  = flag.Bool("finish", false, "let the agent stop, read all, and end")
	until   = flag.String("until", "", "end after a line of this kind")
	leave   = flag.Int("leave", 0, "at the end: may be away so many ms (0: say nothing)")
	end     = flag.Bool("end", false, "at the end: end everything")
	hungFor = flag.Duration("hang", 0, "read nothing for this long after linking")
)

// Rec is a line that was read (To > 0) or a message that is about to be sent (Seq > 0).
type Rec struct {
	App  string `json:",omitempty"`
	To   uint64 `json:",omitempty"`
	N    int    `json:",omitempty"`
	K    string
	Got  uint64 `json:",omitempty"`
	ID   int    `json:",omitempty"`
	MS   int64  `json:",omitempty"`
	Pids []int  `json:",omitempty"`
	Said string `json:",omitempty"`
	Size int    `json:",omitempty"`
	Seq  uint64 `json:",omitempty"`
	Bad  string `json:",omitempty"`
}

var (
	f    *os.File
	at   uint64
	sent []Rec // Seq 1, 2, ...
	open = map[int]bool{}
	c    *wire.Conn

	sends int
)

func keep(rs ...Rec) {
	var b bytes.Buffer
	for _, r := range rs {
		json.NewEncoder(&b).Encode(r)
	}
	if _, err := f.Write(b.Bytes()); err != nil {
		log.Fatal(err)
	}
}

func apply(r Rec) {
	if r.To > 0 {
		at = r.To
	}
	if r.K == "ask" {
		open[r.ID] = true
	}
	if r.Seq > 0 {
		sent = append(sent, r)
		if r.K == "answer" {
			delete(open, r.ID)
		}
	}
}

func load() {
	b, _ := os.ReadFile(*file)
	whole := bytes.LastIndexByte(b, '\n') + 1
	for _, l := range bytes.Split(b[:whole], []byte{'\n'}) {
		var r Rec
		if json.Unmarshal(l, &r) == nil {
			apply(r)
		}
	}
	var err error
	if f, err = os.OpenFile(*file, os.O_CREATE|os.O_WRONLY, 0o600); err != nil {
		log.Fatal(err)
	}
	f.Truncate(int64(whole)) // half a record of an app that was ended
	f.Seek(int64(whole), io.SeekStart)
}

func hello() (h wire.HelloMsg) {
	fmt.Sscan(proto, &h.Proto)
	h.Build, h.Pid = build, os.Getpid()
	return h
}

func dial() wire.HelloMsg {
	began, started := time.Now(), false
	for time.Since(began) < 10*time.Second {
		t := 200 * time.Millisecond
		raw, err := winio.DialPipe(*pipe, &t)
		if errors.Is(err, os.ErrNotExist) && !started && *holder != "" {
			h := exec.Command(*holder, "-pipe", *pipe, "-grace", *grace)
			h.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
			if err := h.Start(); err != nil {
				log.Fatal(err)
			}
			started = true
		}
		if err != nil {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		c = &wire.Conn{ReadWriteCloser: raw}
		c.JSON(wire.Hello, hello())
		kind, p, err := wire.Read(c)
		if err != nil {
			c.Close()
			continue
		}
		if kind == wire.Refused { // the app before this one is not gone yet
			c.Close()
			time.Sleep(2 * time.Millisecond)
			continue
		}
		var h wire.HelloMsg
		json.Unmarshal(p, &h)
		if h.Proto != hello().Proto {
			fmt.Printf("DOES NOT FIT: holder %s speaks %d, app %s speaks %d\n", h.Build, h.Proto, build, hello().Proto)
			os.Exit(3)
		}
		return h
	}
	log.Fatal("no holder")
	panic("")
}

func send(r Rec) {
	b := wire.Message(r.Seq, r.K, r.ID)
	if sends++; *cut != 0 && sends == 3 {
		whole := wire.Frame(wire.Input, wire.Head(1, r.Seq), b)
		n := *cut
		if n < 0 {
			n += len(whole)
		}
		c.Write(whole[:min(max(n, 1), len(whole))])
		fmt.Println("HALF")
		select {}
	}
	if r.Seq == *halfAt {
		whole := wire.Frame(wire.Input, wire.Head(1, r.Seq), b)
		c.Write(whole[:len(whole)/2])
		fmt.Println("HALF")
		select {}
	}
	c.Send(wire.Input, wire.Head(1, r.Seq), b)
}

func next(k string, id int) {
	r := Rec{Seq: uint64(len(sent) + 1), K: k, ID: id}
	keep(r)
	apply(r)
	send(r)
}

func main() {
	flag.Parse()
	load()
	h := dial()
	keep(Rec{App: build, K: "app"})
	if len(h.Agents) == 0 {
		if at > 0 {
			fmt.Println("THE AGENT IS GONE")
			os.Exit(4)
		}
		a := strings.Split(*agent, "|")
		c.JSON(wire.Start, wire.StartMsg{ID: 1, Path: a[0], Args: a[1:], Env: os.Environ()})
		h.Agents = []wire.AgentInfo{{ID: 1}}
	}
	fmt.Println("LINKED")
	time.Sleep(*hungFor)
	c.Send(wire.Attach, wire.Head(1, at))
	for _, r := range sent {
		if r.Seq > h.Agents[0].Last {
			send(r)
		}
	}

	type msg struct {
		kind byte
		p    []byte
	}
	in := make(chan msg, 16)
	go func() {
		r := bufio.NewReaderSize(c, 256<<10)
		for {
			k, p, err := wire.Read(r)
			if err != nil {
				close(in)
				return
			}
			in <- msg{k, p}
		}
	}()
	free := true // one message under way at a time
	for _, r := range sent {
		free = free && (r.Seq <= h.Agents[0].Last)
	}
	if !*silent {
		for id := range open {
			next("answer", id)
		}
	}
	if *finish {
		next("stop", 0)
	}
	var part []byte
	tick := time.NewTicker(2 * time.Millisecond)
	for {
		select {
		case <-tick.C:
			if *say && free && !*finish {
				free = false
				next("say", 0)
			}
		case m, ok := <-in:
			if !ok {
				fmt.Println("HOLDER GONE")
				os.Exit(5)
			}
			switch m.kind {
			case wire.Taken:
				free = true
			case wire.Exit:
				fmt.Println("AGENT ENDED")
				os.Exit(6)
			case wire.Output:
				_, off, b, _ := wire.Split(m.p)
				if off != at+uint64(len(part)) {
					keep(Rec{K: "hole", Bad: fmt.Sprintf("offset %d, expected %d", off, at+uint64(len(part)))})
				}
				part = append(part, b...)
				var rs []Rec
				var asks []int
				done, stopped := false, false
				from := at
				for {
					i := bytes.IndexByte(part, '\n')
					if i < 0 {
						break
					}
					from += uint64(i + 1)
					l, err := wire.Parse(part[:i])
					r := Rec{To: from, N: l.N, K: l.K, Got: l.Seq, ID: l.ID, MS: l.MS, Pids: l.Pids, Said: l.Said, Size: i}
					if err != nil {
						r.Bad = err.Error()
					}
					part = part[i+1:]
					rs = append(rs, r)
					if l.K == "ask" {
						asks = append(asks, l.ID)
					}
					stopped = stopped || l.K == "stopped"
					done = done || l.K == "end" || (*until != "" && l.K == *until)
				}
				if len(rs) == 0 {
					continue
				}
				keep(rs...)
				for _, r := range rs {
					apply(r)
				}
				c.Send(wire.Kept, wire.Head(1, at))
				if !*silent {
					for _, id := range asks {
						next("answer", id)
					}
				}
				if stopped {
					next("bye", 0)
				}
				if done {
					if *end {
						c.Send(wire.End)
						for range in {
						}
					}
					if *leave > 0 {
						c.Send(wire.Detach, wire.Head(0, uint64(*leave)))
					}
					fmt.Println("DONE")
					time.Sleep(20 * time.Millisecond)
					return
				}
			}
		}
	}
}
