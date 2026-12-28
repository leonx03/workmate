package wire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
)

// What follows is only between the made-up app and the made-up agent. The holder uses none of it.

type Line struct {
	N    int    `json:"n"`
	K    string `json:"k"`
	Seq  uint64 `json:"seq,omitempty"`
	ID   int    `json:"id,omitempty"`
	OK   bool   `json:"ok,omitempty"`
	MS   int64  `json:"ms,omitempty"`
	Pids []int  `json:"pids,omitempty"`
	Said string `json:"said,omitempty"`
	Sum  uint32 `json:"sum"`
	Pad  string `json:"pad,omitempty"`
}

func (l Line) sum() uint32 {
	l.Sum = 0
	b, _ := json.Marshal(l)
	return crc32.ChecksumIEEE(b)
}
func (l Line) Bytes() []byte {
	l.Sum = l.sum()
	b, _ := json.Marshal(l)
	return append(b, '\n')
}
func Parse(b []byte) (Line, error) {
	var l Line
	if err := json.Unmarshal(b, &l); err != nil {
		return l, fmt.Errorf("a line that cannot be read, %d bytes: %w", len(b), err)
	}
	if l.sum() != l.Sum {
		return l, fmt.Errorf("line %d is damaged", l.N)
	}
	return l, nil
}

// Message makes the same input for the same number, so that it can be sent again.
func Message(seq uint64, k string, id int) []byte {
	l := Line{Seq: seq, K: k, ID: id, OK: k == "answer"}
	if k == "say" {
		n := int(seq*7919) % 3000
		if seq%4 == 0 {
			n = 2 << 20
		}
		l.Pad = string(bytes.Repeat([]byte{'a' + byte(seq%26)}, n))
	}
	return l.Bytes()
}
