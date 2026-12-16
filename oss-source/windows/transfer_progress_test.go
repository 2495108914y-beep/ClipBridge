package main

import (
	"io"
	"math"
	"strings"
	"testing"
	"time"
)

func TestBarPercentWaitsForReceipt(t *testing.T) {
	for _, tc := range []struct {
		v   fileView
		pct uint64
	}{
		{fileView{ID: txID, Done: 3, Size: 3, Waiting: true}, 0},
		{fileView{ID: txID, Done: 0, Size: 0}, 0},
		{fileView{ID: txID, Done: 1, Size: 3}, 33},
		{fileView{ID: txID, Done: math.MaxInt64 - 1, Size: math.MaxInt64}, 99},
		{fileView{ID: txID, Done: math.MaxInt64, Size: math.MaxInt64}, 99},
		{fileView{ID: txID, Done: 3, Size: 3, Finalizing: true}, 99},
		{fileView{Done: 3, Size: 3}, 0},
		{fileView{Completed: true}, 100},
	} {
		if got := tc.v.barPercent(); got != tc.pct {
			t.Fatalf("bad meter %+v: %d", tc.v, got)
		}
	}
}
func TestReceiptAndConfirmedWrites(t *testing.T) {
	for _, early := range []bool{false, true} {
		f := testTransfers(t)
		if err := f.offer("x.txt", 3, io.NopCloser(strings.NewReader("abc"))); err != nil {
			t.Fatal(err)
		}
		offer := packetOf(t, f.peer.out, "file_offer")
		f.handle(frame{T: "file_accept", ID: offer.ID})
		var chunk, end packet
		select {
		case chunk = <-f.peer.bulk:
		case <-time.After(time.Second):
			t.Fatal("no chunk")
		}
		if v, _ := f.snapshot(); v.Done != 0 || v.Completed {
			t.Fatal("queued chunk counted")
		}
		f.handle(frame{T: "file_done", ID: offer.ID})
		chunk.written()
		select {
		case end = <-f.peer.bulk:
		case <-time.After(time.Second):
			t.Fatal("no end")
		}
		if v, _ := f.snapshot(); v.Done != 3 || v.barPercent() != 99 || v.Completed {
			t.Fatal("wrong progress after chunk")
		}
		if early {
			f.handle(frame{T: "file_done", ID: offer.ID})
		}
		if v, _ := f.snapshot(); v.Completed {
			t.Fatal("end not written")
		}
		end.written()
		if !early {
			if v, _ := f.snapshot(); v.Completed || v.barPercent() != 99 || v.Status != "等待对方保存" {
				t.Fatal("no receipt yet")
			}
			f.handle(frame{T: "file_done", ID: txID})
			if v, _ := f.snapshot(); v.Completed {
				t.Fatal("wrong receipt ID")
			}
			f.handle(frame{T: "file_done", ID: offer.ID})
		}
		if v, _ := f.snapshot(); !v.Completed || v.barPercent() != 100 || v.Done != 3 || v.Name != "" || v.ID != "" {
			t.Fatal("missing receipt state")
		}
		if err := f.offer("second.txt", 0, io.NopCloser(strings.NewReader(""))); err != nil {
			t.Fatal(err)
		}
		next := packetOf(t, f.peer.out, "file_offer")
		f.handle(frame{T: "file_cancel", ID: next.ID})
		if v, _ := f.snapshot(); v.Completed || v.barPercent() != 0 {
			t.Fatal("old success leaked")
		}
	}
}

type meterSink struct {
	fakeFile
	started chan struct{}
	release chan struct{}
}

func (s *meterSink) commit() error { close(s.started); <-s.release; return s.fakeFile.commit() }
func TestMeterConfirmReceive(t *testing.T) {
	for _, failed := range []bool{false, true} {
		f := testTransfers(t)
		dst := &meterSink{fakeFile: fakeFile{closed: make(chan struct{}), fail: failed}, started: make(chan struct{}), release: make(chan struct{})}
		size := int64(3)
		f.handle(frame{T: "file_offer", ID: txID, Name: "x.txt", Size: &size})
		if !f.accept(txID, dst) {
			t.Fatal("no accept")
		}
		packetOf(t, f.peer.out, "file_accept")
		f.handle(frame{T: "file_chunk", ID: txID, Data: "YWJj"})
		f.handle(frame{T: "file_end", ID: txID})
		select {
		case <-dst.started:
		case <-time.After(time.Second):
			close(dst.release)
			t.Fatal("no commit")
		}
		_, v := f.snapshot()
		close(dst.release)
		if v.Completed || v.Done != 3 || v.barPercent() != 99 || !v.Finalizing {
			t.Fatal("premature saved state")
		}
		if failed {
			packetOf(t, f.peer.out, "file_cancel")
		} else {
			packetOf(t, f.peer.out, "file_done")
		}
		if _, v = f.snapshot(); v.Completed == failed || (v.barPercent() == 100) == failed {
			t.Fatal("final status incorrect")
		}
	}
}
