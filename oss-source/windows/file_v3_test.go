package main

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strings"
	"testing"
	"time"
)

func TestLANFileCapabilityCompatibility(t *testing.T) {
	for _, tt := range []struct {
		version, extension  int
		eligible, v2, large bool
	}{
		{0, 0, false, false, false}, {0, 1, true, false, false}, {2, 0, true, true, false},
		{2, 1, true, true, true}, {2, 1, false, true, false}, {2, 2, true, true, false},
		{3, 0, true, false, false}, {3, 1, true, false, false},
	} {
		v2, large := negotiatedFileV(frame{FileV: tt.version, FileLarge: tt.extension}, tt.eligible)
		if v2 != tt.v2 || large != tt.large {
			t.Fatal(tt, v2, large)
		}
		p := &peer{fileV2: v2, fileLarge: large}
		limit := legacyMaxFile
		if v2 {
			limit = maxFile
		}
		if large {
			limit = math.MaxInt64
		}
		if p.fileLimit() != limit {
			t.Fatal(p.fileLimit(), limit)
		}
	}
	_, ordinary, _ := net.ParseCIDR("192.168.32.0/24")
	for _, tt := range []struct {
		ip       string
		eligible bool
	}{
		{"192.168.32.15", true}, {"192.168.33.15", false}, {"100.64.99.11", false},
		{"127.0.0.1", false}, {"1.1.1.1", false}, {"::1", false}, {"fd00::5", false},
	} {
		if got := privateIPv4LAN(&net.TCPAddr{IP: net.ParseIP(tt.ip), Port: 10000}, ordinary); got != tt.eligible {
			t.Fatal(tt, got)
		}
	}
}

func TestSignedLongWireAndFilePercent(t *testing.T) {
	for _, raw := range []string{
		`{"t":"file_offer","size":9223372036854775808}` + "\n",
		`{"t":"file_offer","size":9.223372036854775807e18}` + "\n",
		`{"t":"file_offer","size":"2147483649"}` + "\n",
	} {
		if _, e := readFrame(bufio.NewReader(strings.NewReader(raw)), 2048); e == nil {
			t.Fatal("invalid integral wire size accepted", raw)
		}
	}
	var sizes = []int64{0, 2 << 30, (2 << 30) + 1, 9_007_199_254_740_993, math.MaxInt64}
	for _, size := range sizes {
		offer := frame{T: "file_offer", Name: "large.bin", Size: &size, ID: txID}
		f, e := readFrame(bufio.NewReader(bytes.NewReader(encodeFrame(offer))), 2048)
		if e != nil || f.Size == nil || *f.Size != size {
			t.Fatal(size, f, e)
		}
	}
	for _, tt := range []struct {
		x, total int64
		p        uint64
	}{
		{0, 0, 0}, {1, 3, 33}, {1, 10, 10}, {math.MaxInt64 - 1, math.MaxInt64, 99}, {math.MaxInt64, math.MaxInt64, 100},
	} {
		if got := filePercent(tt.x, tt.total); got != tt.p {
			t.Fatal(tt, got)
		}
	}
	if n, ok := advanceFileCount(math.MaxInt64-7, 7, math.MaxInt64); !ok || n != math.MaxInt64 {
		t.Fatal(n, ok)
	}
	for _, tt := range []struct{ prev, inc, total int64 }{
		{math.MaxInt64 - 7, 8, math.MaxInt64}, {math.MaxInt64, 1, math.MaxInt64}, {-1, 1, 5}, {2, -1, 5}, {9, 0, 5},
	} {
		if _, ok := advanceFileCount(tt.prev, tt.inc, tt.total); ok {
			t.Fatal(tt)
		}
	}
}
func TestV3OffersAndDiskFullCleanup(t *testing.T) {
	f := testTransfers(t)
	f.peer.fileV2, f.peer.fileLarge = true, true
	size := int64(math.MaxInt64)
	if e := f.offer("giant.bin", size, io.NopCloser(strings.NewReader(""))); e != nil {
		t.Fatal(e)
	}
	if offer := packetOf(t, f.peer.out, "file_offer"); offer.Size == nil || *offer.Size != size {
		t.Fatal("sender truncates signed size")
	}
	f.handle(frame{T: "file_offer", Name: "giant.bin", Size: &size, ID: txID})
	if _, rx := f.snapshot(); !rx.Waiting || rx.Size != size {
		t.Fatal("receiver truncates signed size")
	}
	dst := &diskFullSink{finished: make(chan struct{})}
	if !f.accept(txID, dst) {
		t.Fatal("approval failed")
	}
	packetOf(t, f.peer.out, "file_accept")
	f.handle(frame{T: "file_chunk", ID: txID, Data: "YWJj"})
	packetOf(t, f.peer.out, "file_cancel")
	select {
	case <-dst.finished:
	case <-time.After(time.Second):
		t.Fatal("unfinished sink is not cleaned")
	}
	if dst.published || dst.attempts != 1 {
		t.Fatal("partial data visible")
	}
	if _, rx := f.snapshot(); rx.ID != "" {
		t.Fatal("receiver remains busy")
	}
}

type diskFullSink struct {
	finished  chan struct{}
	attempts  int
	published bool
}

func (d *diskFullSink) Write(b []byte) (int, error) {
	d.attempts++
	return 1, errors.New("synthetic disk full")
}
func (d *diskFullSink) commit() error { d.published = true; return nil }
func (d *diskFullSink) abort()        { close(d.finished) }

func TestExplicitLoopbackStillKeeps2GiBCap(t *testing.T) {
	id, e := generate()
	if e != nil {
		t.Fatal(e)
	}
	ln, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	_, netblock, _ := net.ParseCIDR("127.0.0.1/32")
	server, e := listenFileMode(ln, netblock, id, func(event) bool { return true }, true)
	if e != nil {
		t.Fatal(e)
	}
	defer server.stop()
	c, e := tls.Dial("tcp4", ln.Addr().String(), &tls.Config{
		MinVersion: tls.VersionTLS12, InsecureSkipVerify: true,
		VerifyPeerCertificate: func(cert [][]byte, _ [][]*x509.Certificate) error {
			if len(cert) != 1 || !bytes.Equal(cert[0], id.Cert) {
				return fmt.Errorf("unexpected ephemeral cert")
			}
			return nil
		},
	})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, e = c.Write(encodeFrame(frame{T: "hello", Key: id.token(), FileV: 2, FileLarge: 1})); e != nil {
		t.Fatal(e)
	}
	reader := bufio.NewReader(c)
	reply, e := readFrame(reader, 2048)
	if e != nil || reply.T != "ok" || reply.FileV != 2 || reply.FileLarge != 0 {
		t.Fatal(reply, e)
	}
	size := maxFile + 1
	if _, e = c.Write(encodeFrame(frame{T: "file_offer", ID: txID, Name: "synthetic.bin", Size: &size})); e != nil {
		t.Fatal(e)
	}
	reply, e = readFrame(reader, 2048)
	if e != nil || reply.T != "file_reject" {
		t.Fatal(reply, e)
	}
}

func TestV3WaitForSaveBoundedByConnectionInsteadOfSizeOrClock(t *testing.T) {
	now := time.Unix(1820000000, 0)
	pending := newTransfer(txID, "big.bin", "waiting", math.MaxInt64)
	pending.awaitingSave = true
	pending.updated = now.Add(-time.Hour)
	if !transferExpired(pending, &peer{fileV2: true}, now) {
		t.Fatal("V2 save timeout changed")
	}
	lan := &peer{fileV2: true, fileLarge: true}
	if transferExpired(pending, lan, now) {
		t.Fatal("V3 timeout can cut a healthy provider copy")
	}
	pending.awaitingSave = false
	if !transferExpired(pending, lan, now) {
		t.Fatal("V3 stalled stream has no timeout")
	}
	pending.final = true
	if transferExpired(pending, lan, now) {
		t.Fatal("committing receive must complete atomically")
	}
}
