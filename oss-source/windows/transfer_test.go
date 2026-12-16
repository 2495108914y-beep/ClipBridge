package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

const txID = "0123456789abcdef0123456789abcdef"

type fakeFile struct {
	bytes.Buffer
	published, fail bool
	closed          chan struct{}
}

func (s *fakeFile) commit() error {
	if s.fail {
		return errors.New("mock destination exists")
	}
	s.published = true
	return nil
}
func (s *fakeFile) abort() { close(s.closed) }
func (s *fakeFile) wait(t *testing.T) {
	t.Helper()
	select {
	case <-s.closed:
		return
	case <-time.After(time.Second):
		t.Fatal("unfinished sink")
	}
}
func testTransfers(t *testing.T) *transfers {
	c, d := net.Pipe()
	p := &peer{raw: c, out: make(chan packet, 16), bulk: make(chan packet), end: make(chan struct{})}
	f := newTransfers(p, &server{notify: func(e event) bool { return true }})
	t.Cleanup(func() { p.close(); f.drain(); d.Close() })
	return f
}
func packetOf(t *testing.T, ch chan packet, kind string) frame {
	t.Helper()
	select {
	case b := <-ch:
		var m frame
		if err := json.Unmarshal(b.data, &m); err != nil {
			t.Fatal(err)
		}
		if m.T != kind {
			t.Fatalf("got %s; wanted %s", m.T, kind)
		}
		// Consuming the packet simulates a successful write in the in-memory transport.
		if b.written != nil {
			b.written()
		}
		return m
	case <-time.After(2 * time.Second):
		t.Fatalf("never saw %s", kind)
	}
	return frame{}
}
func TestFileValidation(t *testing.T) {
	f := testTransfers(t)
	f.peer.fileV2 = true
	n := int64(5)
	offer := frame{T: "file_offer", ID: txID, Size: &n}
	for _, name := range []string{"", ".", "..", "a/../b", "..\\x", "x\rname", "x\u202e.exe", strings.Repeat("好", 86)} {
		offer.Name = name
		f.handle(offer)
		packetOf(t, f.peer.out, "file_reject")
	}
	offer.Name = "合成测试🌉.bin"
	for _, size := range []int64{-1, maxFile + 1} {
		n = size
		f.handle(offer)
		packetOf(t, f.peer.out, "file_reject")
	}
	n = maxFile
	f.handle(offer)
	if _, rx := f.snapshot(); rx.Size != maxFile || !rx.Waiting {
		t.Fatal("invalid waiting state")
	}
	f.handle(frame{T: "file_chunk", ID: txID, Data: "QUJD"})
	packetOf(t, f.peer.out, "file_reject")
	if _, rx := f.snapshot(); rx.ID != "" {
		t.Fatal("premature data was accepted")
	}
}
func TestFileReceive(t *testing.T) {
	for _, tc := range []struct {
		action  string
		length  int64
		payload string
		want    string
	}{
		{"ok", 3, "YWJj", "file_done"},
		{"empty", 0, "", "file_done"},
		{"truncated", 4, "YWJj", "file_cancel"},
		{"overrun", 2, "YWJj", "file_cancel"},
		{"badBase64", 1, "$$$=", "file_cancel"},
		{"existing", 3, "YWJj", "file_cancel"},
		{"cancel", 4, "YWJj", ""},
		{"pause", 4, "YWJj", ""},
	} {
		t.Run(tc.action, func(t *testing.T) {
			f := testTransfers(t)
			f.handle(frame{T: "file_offer", Name: "测试.txt", ID: txID, Size: &tc.length})
			dst := &fakeFile{closed: make(chan struct{}), fail: tc.action == "existing"}
			if !f.accept(txID, dst) {
				t.Fatal("accept failed")
			}
			packetOf(t, f.peer.out, "file_accept")
			if tc.payload != "" {
				f.handle(frame{T: "file_chunk", ID: txID, Data: tc.payload})
			}
			switch tc.action {
			case "pause":
				f.peer.close()
				f.drain()
			case "cancel":
				f.handle(frame{T: "file_cancel", ID: txID})
			default:
				f.handle(frame{T: "file_end", ID: txID})
			}
			if tc.want != "" {
				packetOf(t, f.peer.out, tc.want)
			}
			dst.wait(t)
			if dst.published != (tc.want == "file_done") {
				t.Fatal("partial data published or missing")
			}
			if dst.published && int64(dst.Len()) != tc.length {
				t.Fatal("wrong data size")
			}
		})
	}
}
func TestFileSend(t *testing.T) {
	for _, n := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, chunkSize*4 + 29} {
		f := testTransfers(t)
		src := bytes.Repeat([]byte{0xC7}, n)
		if err := f.offer("你好.png", int64(n), io.NopCloser(bytes.NewReader(src))); err != nil {
			t.Fatal(err)
		}
		offer := packetOf(t, f.peer.out, "file_offer")
		if !fileID(offer.ID) || offer.Size == nil || *offer.Size != int64(n) {
			t.Fatal("bad metadata")
		}
		f.handle(frame{T: "file_accept", ID: offer.ID})
		var received []byte
		for len(received) < n {
			m := packetOf(t, f.peer.bulk, "file_chunk")
			b, err := base64.StdEncoding.Strict().DecodeString(m.Data)
			if err != nil || len(b) == 0 || len(b) > chunkSize || m.ID != offer.ID {
				t.Fatal("bad chunk")
			}
			received = append(received, b...)
		}
		if !bytes.Equal(src, received) {
			t.Fatal("bytes changed")
		}
		packetOf(t, f.peer.bulk, "file_end")
		f.handle(frame{T: "file_done", ID: offer.ID})
		if tx, _ := f.snapshot(); tx.ID != "" {
			t.Fatal("transfer not closed")
		}
	}
}

func TestV2Validation(t *testing.T) {
	const abcHash = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	for _, tc := range []struct{ hash, want string }{
		{abcHash, "file_done"}, {"", "file_cancel"}, {strings.Repeat("0", 64), "file_cancel"},
		{strings.ToUpper(abcHash), "file_cancel"},
	} {
		f := testTransfers(t)
		f.peer.fileV2 = true
		n := int64(3)
		f.handle(frame{T: "file_offer", Name: "ok.txt", ID: txID, Size: &n})
		dst := &fakeFile{closed: make(chan struct{})}
		if !f.accept(txID, dst) {
			t.Fatal("accept failed")
		}
		packetOf(t, f.peer.out, "file_accept")
		f.handle(frame{T: "file_chunk", ID: txID, Data: "YWJj"})
		f.handle(frame{T: "file_end", ID: txID, SHA256: tc.hash})
		packetOf(t, f.peer.out, tc.want)
		dst.wait(t)
		if dst.published != (tc.want == "file_done") {
			t.Fatal("hash check not enforced")
		}
	}
	f := testTransfers(t)
	f.peer.fileV2 = true
	if err := f.offer("ok.txt", 3, io.NopCloser(strings.NewReader("abc"))); err != nil {
		t.Fatal(err)
	}
	offer := packetOf(t, f.peer.out, "file_offer")
	f.handle(frame{T: "file_accept", ID: offer.ID})
	packetOf(t, f.peer.bulk, "file_chunk")
	if end := packetOf(t, f.peer.bulk, "file_end"); end.SHA256 != abcHash {
		t.Fatal("wrong outgoing SHA256")
	}
}

func TestLegacyLimit(t *testing.T) {
	f := testTransfers(t)
	n := legacyMaxFile + 1
	f.handle(frame{T: "file_offer", Name: "x.bin", ID: txID, Size: &n})
	packetOf(t, f.peer.out, "file_reject")
	if err := f.offer("x.bin", n, io.NopCloser(strings.NewReader(""))); err == nil || !strings.Contains(err.Error(), "升级") {
		t.Fatal("need explicit upgrade")
	}
	n = legacyMaxFile
	f.handle(frame{T: "file_offer", Name: "x.bin", ID: txID, Size: &n})
	if _, rx := f.snapshot(); !rx.Waiting || rx.Size != legacyMaxFile {
		t.Fatal("legacy edge")
	}
}

func TestProgress2GiB(t *testing.T) {
	if maxFile != 2147483648 || !strings.Contains((fileView{ID: txID, Size: maxFile, Done: maxFile - 1}).label(), "99%") {
		t.Fatal("32-bit overflow")
	}
	f := testTransfers(t)
	f.peer.fileV2 = true
	if err := f.offer("x.bin", maxFile, io.NopCloser(strings.NewReader(""))); err != nil {
		t.Fatal(err)
	}
	m := packetOf(t, f.peer.out, "file_offer")
	if *m.Size != maxFile {
		t.Fatal("incorrect advertised size")
	}
}
