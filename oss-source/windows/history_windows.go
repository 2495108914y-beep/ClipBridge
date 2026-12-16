package main

import (
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type historySave struct {
	list    []historyItem
	done    chan error
	barrier bool
}
type historyStore struct {
	path      string
	requests  chan historySave
	report    func()
	plaintext bool
}

func initStore(dir string, report func()) *historyStore {
	s := &historyStore{path: filepath.Join(dir, "history.bin"), requests: make(chan historySave, 1), report: report}
	go s.run()
	return s
}
func initPlainStore(dir string, report func()) *historyStore {
	s := &historyStore{path: filepath.Join(dir, plainHistoryName), requests: make(chan historySave, 1), report: report, plaintext: true}
	go s.run()
	return s
}
func readPlainHistory(path string) ([]historyItem, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > plainHistoryCap {
		return nil, errors.New("invalid plain history file")
	}
	b, err := limited(path, plainHistoryCap)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	return decodePlainHistory(b)
}

const plainStagePrefix = ".history-plain-pending-"

func discardPlainStages(dir string) error {
	items, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var result error
	for _, f := range items {
		if strings.HasPrefix(f.Name(), plainStagePrefix) && strings.HasSuffix(f.Name(), ".tmp") &&
			!f.IsDir() {
			if err := os.Remove(filepath.Join(dir, f.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				result = err
			}
		}
	}
	return result
}

func persistPlain(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), plainStagePrefix+"*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	n, err := f.Write(b)
	if err == nil && n != len(b) {
		err = errors.New("short plain history write")
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return windows.MoveFileEx(wide(f.Name()), wide(path), windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func loadHistory(path string) ([]historyItem, error) {
	blob, err := limited(path, 20<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b, err := transform(blob, false)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	var list []historyItem
	if err = json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	if len(list) > historyLimit {
		return nil, errors.New("invalid history length")
	}
	filtered := list[:0]
	for _, item := range list {
		if safeHistory(string(item.Text)) {
			filtered = append(filtered, item)
		}
	}
	return filtered, nil
}
func (s *historyStore) save(list []historyItem) error {
	if len(list) == 0 {
		if s.plaintext {
			// Attempt both cleanup actions even if one fails.
			cleanup := discardPlainStages(filepath.Dir(s.path))
			err := os.Remove(s.path)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			return errors.Join(cleanup, err)
		}
		err := os.Remove(s.path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if s.plaintext {
		b, err := encodePlainHistory(list)
		if err != nil {
			return err
		}
		defer clear(b)
		return persistPlain(s.path, b)
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	defer clear(b)
	encrypted, err := transform(b, true)
	if err != nil {
		return err
	}
	return persist(s.path, encrypted)
}
func (s *historyStore) run() {
	var lastErr error
	for req := range s.requests {
		if req.barrier {
			req.done <- lastErr
			continue
		}
		// Brief coalescing; large DPAPI writes never block clipboard handling.
		if req.done == nil {
			time.Sleep(210 * time.Millisecond)
			select {
			case next := <-s.requests:
				if next.barrier {
					lastErr = s.save(req.list)
					if lastErr != nil {
						s.report()
					}
					next.done <- lastErr
					continue
				}
				req = next
			default:
			}
		}
		lastErr = s.save(req.list)
		if req.done != nil {
			req.done <- lastErr
		} else if lastErr != nil {
			s.report()
		}
	}
}

// Called exclusively from the Win32 UI thread; old snapshots are immutable.
func (s *historyStore) queue(list []historyItem) {
	select {
	case <-s.requests:
	default:
	}
	s.requests <- historySave{list: list}
}
func (s *historyStore) flush(list []historyItem) error {
	select {
	case <-s.requests:
	default:
	}
	done := make(chan error, 1)
	s.requests <- historySave{list: list, done: done}
	return <-done
}
func (s *historyStore) checkpoint() error {
	done := make(chan error, 1)
	s.requests <- historySave{done: done, barrier: true}
	return <-done
}
func (a *ui) initHistory() {
	dir := a.paths.profileDir
	report := func() { post.Call(a.hwnd, appHistoryError, 0, 0) }
	// Encrypted archives are left untouched for downgrade/recovery, not opened at launch.
	a.plainHS = initPlainStore(dir, report)
	if a.prefs.RememberPlainHistory {
		plain, err := readPlainHistory(a.plainHS.path)
		if err != nil {
			a.plainHistoryError = true
		} else {
			a.plainClips = plain
		}
	}
	// A default/missing preference is not authority to erase a database.
	a.resetHistoryView()
}

func (a *ui) resetHistoryView() {
	a.clips = a.plainClips
	a.historyPage = 0
	a.historySelection = -1
}

func (a *ui) flushHistory() error {
	if a.plainHS == nil {
		return nil
	}
	return a.plainHS.checkpoint()
}

func (a *ui) appendHistory(text string, fromPhone bool) {
	if !a.prefs.RememberPlainHistory || a.plainHS == nil || a.plainHistoryError || !safePlainHistory(text) {
		return
	}
	prev := a.plainClips
	next := addClip(prev, text, fromPhone, time.Now())
	if len(next) == 0 || len(prev) > 0 && &next[0] == &prev[0] {
		return
	}
	a.plainClips = next
	a.plainHS.queue(next)
	a.clips = next
	if a.screen == screenHistory {
		a.historyPage = 0
		a.historySelection = -1
		a.redraw()
	}
}

func (a *ui) toggleHistory() {
	next := a.prefs
	next.RememberPlainHistory = !next.RememberPlainHistory
	var retained []historyItem
	if next.RememberPlainHistory {
		if !popup(a.hwnd, "开启后将保留并加载此目录可读取的原有明文历史，并明文保存之后同步的文字。能访问此 Windows 账户文件的工具可能看到记录。不会解密旧历史或上传记录。确定开启？", 0x124) {
			return
		}
		var err error
		retained, err = readPlainHistory(a.plainHS.path)
		if err != nil {
			a.plainHistoryError = true
			a.say("旧明文文件无法读取，未清空，也未开启新记录")
			return
		}
	} else if !popup(a.hwnd, "关闭并清空这台电脑的明文历史？旧加密历史和系统剪贴板不受影响。", 0x124) {
		return
	}
	if !a.savePrefs(next) {
		return
	}
	a.plainClips = retained
	a.resetHistoryView()
	if next.RememberPlainHistory {
		a.plainHistoryError = false
		a.say("明文历史已开启；保留此目录原有的可读记录")
		return
	}
	if err := a.plainHS.flush(nil); err != nil {
		a.plainHistoryError = true
		a.say("明文记录已关闭，但旧文件清理失败，请重试")
		return
	}
	a.plainHistoryError = false
	a.say("明文历史已关闭并清空")
}

func (a *ui) historyCanClear() bool {
	return len(a.clips) != 0 || a.plainHistoryError
}
func (a *ui) updateSelectedHistory(next []historyItem) {
	a.clips, a.plainClips = next, next
}

func (a *ui) wipeClips() {
	if !a.historyCanClear() || !popup(a.hwnd, "清空当前显示的本机历史？系统剪贴板不受影响。", 0x124) {
		return
	}
	if err := a.plainHS.flush(nil); err != nil {
		a.say("清空未完成，请重试")
		return
	}
	a.updateSelectedHistory(nil)
	a.plainHistoryError = false
	a.historySelection = -1
	a.historyPage = 0
	a.say("当前历史已清空")
}

func (a *ui) deleteClip() {
	i := a.historySelection
	if i < 0 || i >= len(a.clips) {
		return
	}
	next := append([]historyItem(nil), a.clips[:i]...)
	next = append(next, a.clips[i+1:]...)
	if err := a.plainHS.flush(next); err != nil {
		a.say("删除未完成，请重试")
		return
	}
	a.updateSelectedHistory(next)
	a.historySelection = -1
	a.historyPage = min(a.historyPage, (max(1, len(a.clips))-1)/historyRows)
	a.say("已删除这条本机历史")
}
func (a *ui) restoreClip() {
	i := a.historySelection
	if i < 0 || i >= len(a.clips) {
		return
	}
	if a.cb.write(string(a.clips[i].Text), false) {
		a.say("已复制选中条目；不会发往手机")
	} else {
		a.say("系统剪贴板正忙，请再试一次")
	}
}
func (a *ui) toggleLogin() {
	if err := switchLogin(!a.runningAtLogin); err != nil {
		a.say("无法更改 Windows 登录启动设置")
		return
	}
	a.runningAtLogin = !a.runningAtLogin
	if a.runningAtLogin {
		a.say("已启用登录启动，默认保持暂停")
	} else {
		next := a.prefs
		next.ResumeLAN = false
		next.Last = binding{}
		if a.savePrefs(next) {
			a.say("已关闭登录启动和自动恢复")
		} else {
			a.say("已关闭登录启动；原恢复偏好未能清除")
		}
	}
}
