package main

// Streaming transport exercise; opt-in because it encodes, decodes and hashes
// two GiB of generated data.  Nothing touches a real user file or clipboard.
// Run on the host with CLIPBRIDGE_TEST_2G=1 go test -run TestTwoGiBStream .
import (
	"io"
	"os"
	"testing"
)

type zeroStream struct{}

func (zeroStream) Read(b []byte) (int, error) { clear(b); return len(b), nil }

type nullSink struct {
	n         int64
	committed bool
	closed    chan struct{}
}

func (s *nullSink) Write(p []byte) (int, error) { s.n += int64(len(p)); return len(p), nil }
func (s *nullSink) commit() error               { s.committed = true; return nil }
func (s *nullSink) abort()                      { close(s.closed) }

func TestTwoGiBStream(t *testing.T) {
	if os.Getenv("CLIPBRIDGE_TEST_2G") != "1" {
		t.Skip("opt in with CLIPBRIDGE_TEST_2G=1")
	}
	exerciseLargeFile(t, maxFile, false, "a7c744c13cc101ed66c29f672f92455547889cc586ce6d44fe76ae824958ea51")
}
func TestLANSignedLongStreamingPast2GiB(t *testing.T) {
	if os.Getenv("CLIPBRIDGE_TEST_LARGE_LAN") != "1" {
		t.Skip("opt in with CLIPBRIDGE_TEST_LARGE_LAN=1")
	}
	exerciseLargeFile(t, maxFile+123, true, "34498f61c8570e34b2c8a12b37dd6e35ec10dcf32d5da3974e88e9bc808abc5d")
}

func exerciseLargeFile(t *testing.T, size int64, large bool, digest string) {
	t.Helper()
	a, b := testTransfers(t), testTransfers(t)
	a.peer.fileV2, b.peer.fileV2 = true, true
	a.peer.fileLarge, b.peer.fileLarge = large, large
	if err := a.offer("synthetic.bin", size, io.NopCloser(io.LimitReader(zeroStream{}, size))); err != nil {
		t.Fatal(err)
	}
	offer := packetOf(t, a.peer.out, "file_offer")
	b.handle(offer)
	dest := &nullSink{closed: make(chan struct{})}
	if !b.accept(offer.ID, dest) {
		t.Fatal("no accept")
	}
	a.handle(packetOf(t, b.peer.out, "file_accept"))
	for n := int64(0); n < size; n += chunkSize {
		b.handle(packetOf(t, a.peer.bulk, "file_chunk"))
		if n == int64(chunkSize)*50_000 {
			if !a.peer.send("中途剪贴板测试") || packetOf(t, a.peer.out, "clip").Text != "中途剪贴板测试" {
				t.Fatal("no parallel clipboard")
			}
		}
	}
	end := packetOf(t, a.peer.bulk, "file_end")
	if end.SHA256 != digest {
		t.Fatal("invalid streamed SHA-256")
	}
	b.handle(end)
	a.handle(packetOf(t, b.peer.out, "file_done"))
	<-dest.closed
	if !dest.committed || dest.n != size {
		t.Fatal("loss or overflow")
	}
	if tx, _ := a.snapshot(); tx.ID != "" || tx.Status != "对方已保存" {
		t.Fatal("incomplete sender")
	}
	t.Logf("PASS %d bytes; %s", dest.n, end.SHA256)
}
