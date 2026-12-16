package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	legacyMaxFile int64 = 128 << 20
	maxFile       int64 = 2 << 30 // V2 cap; also used for private VPN and public relay
	chunkSize           = 24576
	offerTimeout        = 90 * time.Second
	// Android may still be copying a verified 2 GiB staging file to a provider.
	saveTimeout = 10 * time.Minute
)

// The sink is created only after the user has chosen a destination. commit
// publishes a complete file atomically. abort cleans unfinished temporary data.
type sink interface {
	io.Writer
	commit() error
	abort()
}
type automaticSink interface {
	sink
	automaticReceipt()
}

type fileView struct {
	offered               time.Time
	ticket                *byte // Local only: an offer ID may be reused after cancellation.
	ID, Name, Status      string
	Size, Done            int64
	Waiting               bool
	Finalizing, Completed bool
}

func (v fileView) label() string {
	if v.ID == "" {
		return v.Status
	}
	if v.Waiting {
		return fmt.Sprintf("%s · %s · %s", v.Status, byteSize(v.Size), v.Name)
	}
	return fmt.Sprintf("%s %d%% · %s", v.Status, v.barPercent(), v.Name)
}

// 100% is a receipt, not a socket-buffer estimate. Empty files also wait for it.
func (v fileView) barPercent() uint64 {
	if v.Completed {
		return 100
	}
	if v.ID == "" || v.Waiting {
		return 0
	}
	return min(uint64(99), filePercent(v.Done, v.Size))
}

func filePercent(done, size int64) uint64 {
	if done <= 0 || size <= 0 {
		return 0
	}
	if done >= size {
		return 100
	}
	// Widen before multiplying. Even at MaxInt64, quotient is <= 99.
	hi, lo := bits.Mul64(uint64(done), 100)
	pct, _ := bits.Div64(hi, lo, uint64(size))
	return pct
}
func advanceFileCount(done, delta, total int64) (int64, bool) {
	if total < 0 || done < 0 || done > total || delta < 0 || delta > total-done {
		return done, false
	}
	return done + delta, true
}
func (p *peer) fileLimit() int64 {
	if !p.fileV2 {
		return legacyMaxFile
	}
	if p.fileLarge {
		return math.MaxInt64
	}
	return maxFile
}
func byteSize(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	}
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	if n >= 1024 {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%d B", n)
}

type filePart struct {
	bytes  []byte // nil is the end marker; never used for a zero-length chunk
	sha256 string
}
type transfer struct {
	fileView
	updated, lastUI                time.Time
	stop                           chan struct{}
	src                            io.ReadCloser
	data                           chan filePart
	final, awaitingSave, automatic bool
	endQueued, earlyReceipt        bool
}
type transfers struct {
	work           sync.WaitGroup
	peer           *peer
	server         *server
	mu             sync.Mutex
	tx, rx         *transfer
	sent, received fileView
}

func newTransfers(p *peer, s *server) *transfers {
	f := &transfers{peer: p, server: s}
	go f.watch()
	return f
}
func (f *transfers) event(what string) { f.server.notify(event{f.server, f.peer, "files", what}) }
func (f *transfers) snapshot() (fileView, fileView) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tx, rx := f.sent, f.received
	if f.tx != nil {
		tx = f.tx.fileView
	}
	if f.rx != nil {
		rx = f.rx.fileView
		rx.Finalizing = f.rx.final
	}
	return tx, rx
}
func fileID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
func validName(name string) bool {
	if name == "" || len(name) > 255 || !utf8.ValidString(name) || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || strings.TrimSpace(name) == "" {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) && r != '\u200d' {
			return false
		}
	}
	return true
}
func newTransfer(id, name, status string, size int64) *transfer {
	return &transfer{fileView: fileView{offered: time.Now(), ticket: new(byte), ID: id, Name: name, Status: status, Size: size, Waiting: true}, updated: time.Now(), stop: make(chan struct{})}
}
func (f *transfers) alive() bool {
	select {
	case <-f.peer.end:
		return false
	default:
		return true
	}
}
func (f *transfers) control(t, id string) bool {
	if !f.peer.enqueue(frame{T: t, ID: id}) {
		f.peer.close()
		return false
	}
	return true
}

// Caller holds mu throughout detachment to keep cancellation idempotent.
func (f *transfers) detach(v *transfer, status string) {
	f.finish(v, status, false)
}
func (f *transfers) finish(v *transfer, status string, success bool) {
	if v == nil {
		return
	}
	result := fileView{Status: status}
	if success {
		// No peer name, filename or old ticket remains on the finished card.
		result.Completed, result.Size, result.Done = true, v.Size, v.Size
	}
	if v == f.tx {
		f.tx = nil
		f.sent = result
	} else if v == f.rx {
		f.rx = nil
		f.received = result
	} else {
		return
	}
	close(v.stop)
	if v.src != nil {
		v.src.Close()
	}
}
func (f *transfers) cancel(id, reason string, send bool) {
	f.mu.Lock()
	var active *transfer
	if f.tx != nil && f.tx.ID == id {
		active = f.tx
	} else if f.rx != nil && f.rx.ID == id {
		active = f.rx
	}
	if active == nil || active.final {
		f.mu.Unlock()
		return
	}
	kind := "file_cancel"
	if active == f.rx && active.Waiting {
		kind = "file_reject"
	}
	f.detach(active, reason)
	f.mu.Unlock()
	if send {
		f.control(kind, id)
	}
	f.event("update")
}

// Revoke only an in-flight automatic receive, never a manual receive or
// outgoing transfer. Once the atomic commit is in progress it must finish.
func (f *transfers) revokeAutomatic() {
	f.mu.Lock()
	v := f.rx
	if v == nil || !v.automatic || v.final {
		f.mu.Unlock()
		return
	}
	f.detach(v, "自动接收已停止")
	f.control("file_cancel", v.ID)
	f.mu.Unlock()
	f.event("update")
}
func (f *transfers) drain() {
	f.mu.Lock()
	f.detach(f.tx, "连接中断")
	f.detach(f.rx, "连接中断")
	f.mu.Unlock()
	f.work.Wait()
}
func transferExpired(v *transfer, p *peer, now time.Time) bool {
	if v == nil || v.final {
		return false
	}
	ttl := offerTimeout
	if v.awaitingSave && p.fileV2 {
		// Provider finalization may copy a very large verified V3 file.
		// Remain cancellable and bound by the current live TLS connection.
		if p.fileLarge {
			return false
		}
		ttl = saveTimeout
	}
	return now.Sub(v.updated) > ttl
}
func (f *transfers) watch() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-f.peer.end:
			f.mu.Lock()
			f.detach(f.tx, "连接中断")
			f.detach(f.rx, "连接中断")
			f.mu.Unlock()
			return
		case <-ticker.C:
			f.mu.Lock()
			now := time.Now()
			for _, v := range []*transfer{f.tx, f.rx} {
				if transferExpired(v, f.peer, now) {
					kind := "file_cancel"
					if v == f.rx && v.Waiting {
						kind = "file_reject"
					}
					f.detach(v, "传输已超时")
					f.control(kind, v.ID)
					f.event("update")
				}
			}
			f.mu.Unlock()
		}
	}
}
func (f *transfers) offer(name string, n int64, src io.ReadCloser) error {
	var nonce [16]byte
	_, err := rand.Read(nonce[:])
	if err != nil || !validName(name) || n < 0 {
		src.Close()
		return errors.New("请选择文件名和大小有效的普通文件")
	}
	if n > f.peer.fileLimit() {
		src.Close()
		if !f.peer.fileV2 {
			return errors.New("旧版连接仅支持 128 MiB 以内的文件，更大的文件请先升级")
		}
		return errors.New("当前连接仅支持 2 GiB；更大的文件需双方升级并使用普通局域网")
	}
	id := hex.EncodeToString(nonce[:])
	f.mu.Lock()
	if !f.alive() || f.tx != nil || f.rx != nil && f.rx.ID == id {
		f.mu.Unlock()
		src.Close()
		return errors.New("连接已断开或已有文件正在发送")
	}
	f.tx = newTransfer(id, name, "等待手机接收", n)
	f.tx.src = src
	ok := f.peer.enqueue(frame{T: "file_offer", Name: name, ID: id, Size: &n})
	if !ok {
		f.detach(f.tx, "文件未发出")
	}
	f.mu.Unlock()
	if !ok {
		return errors.New("无法发出请求，请检查连接")
	}
	f.event("update")
	return nil
}
func (f *transfers) accept(id string, dst sink) bool {
	return f.acceptTicket(id, nil, dst)
}
func (f *transfers) acceptTicket(id string, ticket *byte, dst sink) bool {
	f.mu.Lock()
	v := f.rx
	if !f.alive() || v == nil || v.ID != id || ticket != nil && v.ticket != ticket || !v.Waiting || time.Since(v.updated) > offerTimeout {
		f.mu.Unlock()
		dst.abort()
		return false
	}
	_, v.automatic = dst.(automaticSink)
	v.Waiting = false
	v.Status = "正在接收"
	v.data = make(chan filePart, 6)
	v.updated = time.Now()
	ok := f.control("file_accept", id)
	if !ok {
		f.detach(v, "手机已断开")
	} else {
		f.work.Add(1)
	}
	f.mu.Unlock()
	if ok {
		go f.receive(v, dst)
	} else {
		dst.abort()
	}
	f.event("update")
	return ok
}
func (f *transfers) progress(v *transfer, n int64) {
	f.mu.Lock()
	if f.rx != v && f.tx != v {
		f.mu.Unlock()
		return
	}
	next, ok := advanceFileCount(v.Done, n, v.Size)
	if !ok {
		f.mu.Unlock()
		return
	}
	v.Done = next
	v.updated = time.Now()
	update := time.Since(v.lastUI) >= 200*time.Millisecond
	if update {
		v.lastUI = v.updated
	}
	f.mu.Unlock()
	if update {
		f.event("progress")
	}
}
func (f *transfers) bulk(v *transfer, m frame, written func()) bool {
	b := encodeFrame(m)
	if len(b) == 0 {
		return false
	}
	select {
	case <-v.stop:
		return false
	case <-f.peer.end:
		return false
	case f.peer.bulk <- packet{data: b, stop: v.stop, written: written}:
		return true
	}
}
func (f *transfers) send(v *transfer) {
	digest := sha256.New()
	buf := make([]byte, chunkSize)
	left := v.Size
	for left > 0 {
		select {
		case <-v.stop:
			return
		default:
		}
		n, err := io.ReadFull(v.src, buf[:min(int64(chunkSize), left)])
		if err != nil {
			f.cancel(v.ID, "无法读取源文件", true)
			return
		}
		if f.peer.fileV2 {
			digest.Write(buf[:n])
		}
		if !f.bulk(v, frame{T: "file_chunk", ID: v.ID, Data: base64.StdEncoding.EncodeToString(buf[:n])}, func() { f.progress(v, int64(n)) }) {
			return
		}
		left -= int64(n)
	}
	var extra [1]byte
	if n, err := v.src.Read(extra[:]); n != 0 || err != io.EOF {
		f.cancel(v.ID, "源文件已变化", true)
		return
	}
	f.mu.Lock()
	if f.tx != v {
		f.mu.Unlock()
		return
	}
	v.endQueued = true
	f.mu.Unlock()
	end := frame{T: "file_end", ID: v.ID}
	if f.peer.fileV2 {
		end.SHA256 = hex.EncodeToString(digest.Sum(nil))
	}
	f.bulk(v, end, func() {
		f.mu.Lock()
		if f.tx != v {
			f.mu.Unlock()
			return
		}
		v.Status = "等待对方保存"
		v.awaitingSave = true
		v.updated = time.Now()
		// A concurrent reader may receive file_done just before Write returns.
		if v.earlyReceipt && v.Done == v.Size {
			f.finish(v, "对方已保存", true)
		}
		f.mu.Unlock()
		f.event("update")
	})
}
func (f *transfers) receive(v *transfer, dst sink) {
	defer f.work.Done()
	defer dst.abort()
	digest := sha256.New()
	var total int64
	for {
		select {
		case <-v.stop:
			return
		case <-f.peer.end:
			return
		case part := <-v.data:
			piece := part.bytes
			if piece != nil {
				next, valid := advanceFileCount(total, int64(len(piece)), v.Size)
				if !valid {
					f.cancel(v.ID, "文件长度不符", true)
					return
				}
				n, err := dst.Write(piece)
				if err != nil || n != len(piece) {
					f.cancel(v.ID, "无法写入目标文件", true)
					return
				}
				if f.peer.fileV2 {
					digest.Write(piece)
				}
				total = next
				f.progress(v, int64(n))
				continue
			}
			if total != v.Size {
				f.cancel(v.ID, "文件长度不符", true)
				return
			}
			if f.peer.fileV2 && part.sha256 != hex.EncodeToString(digest.Sum(nil)) {
				f.cancel(v.ID, "文件校验失败，未保存", true)
				return
			}
			f.mu.Lock()
			if f.rx != v || !f.alive() {
				f.mu.Unlock()
				return
			}
			v.final = true
			v.Status = "正在保存"
			f.mu.Unlock()
			f.event("update")
			err := dst.commit()
			kind, status := "file_done", "已保存到所选位置"
			if err != nil {
				kind, status = "file_cancel", "保存失败，请检查位置或重名文件"
			}
			result := "update"
			f.mu.Lock()
			if f.rx == v {
				if _, auto := dst.(automaticSink); auto && err == nil {
					result, status = "auto-saved", "文件已自动保存到默认目录"
				}
				f.finish(v, status, err == nil)
				f.control(kind, v.ID)
			}
			f.mu.Unlock()
			f.event(result)
			return
		}
	}
}
func (f *transfers) handle(m frame) {
	if !fileID(m.ID) {
		return
	}
	switch m.T {
	case "file_offer":
		if !validName(m.Name) || m.Size == nil || *m.Size < 0 || *m.Size > f.peer.fileLimit() {
			f.control("file_reject", m.ID)
			return
		}
		f.mu.Lock()
		if !f.alive() || f.rx != nil || f.tx != nil && m.ID == f.tx.ID {
			f.mu.Unlock()
			f.control("file_reject", m.ID)
			return
		}
		f.rx = newTransfer(m.ID, m.Name, "待接收", *m.Size)
		f.mu.Unlock()
		f.event("offer")
	case "file_accept":
		f.mu.Lock()
		v := f.tx
		if v == nil || m.ID != v.ID || !v.Waiting || !f.alive() {
			f.mu.Unlock()
			return
		}
		if time.Since(v.updated) > offerTimeout {
			f.detach(v, "传输已超时")
			f.mu.Unlock()
			f.control("file_cancel", m.ID)
			f.event("update")
			return
		}
		v.Waiting = false
		v.Status = "正在发送"
		v.updated = time.Now()
		f.work.Add(1)
		f.mu.Unlock()
		go func() { defer f.work.Done(); f.send(v) }()
		f.event("update")
	case "file_cancel":
		f.cancel(m.ID, "对方已取消", false)
	case "file_done", "file_reject":
		f.mu.Lock()
		if v := f.tx; v != nil && v.ID == m.ID {
			if m.T == "file_done" && !v.Waiting && v.Done == v.Size && v.endQueued {
				if v.awaitingSave {
					f.finish(v, "对方已保存", true)
				} else {
					v.earlyReceipt = true
				}
			}
			if m.T == "file_reject" && v.Waiting {
				f.detach(v, "对方已拒绝")
			}
		}
		f.mu.Unlock()
		f.event("update")
	case "file_chunk", "file_end":
		f.mu.Lock()
		v := f.rx
		if v == nil || m.ID != v.ID || v.final {
			f.mu.Unlock()
			return
		}
		if v.Waiting {
			f.mu.Unlock()
			f.cancel(m.ID, "未获同意，拒绝接收", true)
			return
		}
		f.mu.Unlock()
		var piece []byte
		if m.T == "file_chunk" {
			var err error
			if len(m.Data) == 0 || len(m.Data) > base64.StdEncoding.EncodedLen(chunkSize) || strings.ContainsAny(m.Data, "\r\n") {
				f.cancel(m.ID, "无效的文件数据", true)
				return
			}
			piece, err = base64.StdEncoding.Strict().DecodeString(m.Data)
			if err != nil || len(piece) == 0 || len(piece) > chunkSize {
				f.cancel(m.ID, "文件块不合法", true)
				return
			}
		}
		part := filePart{bytes: piece}
		if m.T == "file_end" && f.peer.fileV2 {
			if len(m.SHA256) != sha256.Size*2 {
				f.cancel(m.ID, "缺少文件校验，未保存", true)
				return
			}
			part.sha256 = m.SHA256
		}
		select {
		case v.data <- part:
		case <-v.stop:
		case <-f.peer.end:
		}
	}
}
