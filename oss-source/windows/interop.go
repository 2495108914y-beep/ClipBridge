//go:build interop && !windows

// Synthetic loopback-only fixture. Uses ephemeral credentials and volatile
// buffers instead of a real clipboard or file system.
package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
)

type memoryFile struct {
	bytes.Buffer
	name     string
	complete bool
}

func (m *memoryFile) commit() error { m.complete = true; return nil }
func (m *memoryFile) abort()        {}
func main() {
	id, err := generate()
	if err != nil {
		panic(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:45873")
	if err != nil {
		panic(err)
	}
	_, subnet, _ := net.ParseCIDR("127.0.0.1/32")
	queue := make(chan event, 128)
	s, err := listen(ln, subnet, id, func(e event) bool {
		select {
		case queue <- e:
			return true
		default:
			return false
		}
	})
	if err != nil {
		panic(err)
	}
	defer s.stop()
	fmt.Println(id.uri("127.0.0.1"))
	var mem *memoryFile
	for e := range queue {
		switch e.kind {
		case "up", "down":
			mem = nil
		case "clip":
			if !strings.HasPrefix(e.text, "回传：") {
				text := "回传：" + e.text
				if len(text) > maxText {
					text = e.text
				}
				e.who.send(text)
			}
		case "files":
			if s.active() != e.who {
				continue
			}
			f := e.who.files
			_, rx := f.snapshot()
			if e.text == "offer" && rx.Waiting {
				if rx.Name == "QA-拒绝.txt" || rx.Size > 4<<20 {
					f.cancel(rx.ID, "rejected", true)
					continue
				}
				mem = &memoryFile{name: rx.Name}
				if !f.accept(rx.ID, mem) {
					mem = nil
				}
			} else if rx.ID == "" && mem != nil {
				if mem.complete {
					f.offer(mem.name, int64(mem.Len()), io.NopCloser(bytes.NewReader(mem.Bytes())))
				}
				mem = nil
			}
		}
	}
}
