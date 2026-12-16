package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"
)

func (a *ui) bookPath() string {
	// A full desktop pairing reset replaces its certificate and thus the scope.
	return filepath.Join(a.paths.profileDir, "devices-"+fileDigest(a.id.Cert)+".bin")
}
func (a *ui) loadPhones() {
	a.bookBlocked = true
	if a.id == nil {
		return
	}
	pin := fileDigest(a.id.Cert)
	b, e := limited(a.bookPath(), 256<<10)
	if errors.Is(e, os.ErrNotExist) {
		a.book = phoneBook{Version: 1, Desktop: pin}
		a.bookBlocked = false
		return
	}
	if e == nil {
		if raw, err := transform(b, false); err == nil {
			defer clear(raw)
			var data phoneBook
			if json.Unmarshal(raw, &data) == nil && data.valid(pin) {
				a.book = data
				a.bookBlocked = false
				return
			}
		}
	}
	a.note = "设备列表读取失败，已暂停；未覆盖原数据"
}
func (a *ui) savePhones(next phoneBook) bool {
	if a.bookBlocked || a.id == nil || !next.valid(fileDigest(a.id.Cert)) {
		return false
	}
	raw, e := json.Marshal(next)
	if e != nil {
		return false
	}
	defer clear(raw)
	ciphertext, e := transform(raw, true)
	if e != nil || persist(a.bookPath(), ciphertext) != nil {
		return false
	}
	a.book = next
	return true
}
func (a *ui) selectedPhone() (savedPhone, bool) {
	mode := a.prefs.networkMode()
	if mode >= networkInvalid || a.bookBlocked {
		return savedPhone{}, false
	}
	return a.book.Routes[mode].selected()
}
func deviceRoute(mode int) string {
	if mode >= networkInvalid || mode < 0 {
		return ""
	}
	return [3]string{"LAN", "RELAY", "VPN"}[mode]
}
func (a *ui) checkedIdentity(mode int) (*identity, *deviceGate) {
	if a.id == nil || a.bookBlocked || deviceRoute(mode) == "" {
		return nil, nil
	}
	id := *a.id
	list := a.book.Routes[mode]
	gate := &deviceGate{route: deviceRoute(mode)}
	if a.newPhone {
		if len(list.Phones) >= phoneLimit {
			return nil, nil
		}
		id.Token = make([]byte, 32)
		if _, err := rand.Read(id.Token); err != nil {
			return nil, nil
		}
	} else if p, found := list.selected(); found {
		id.Token = p.Token
		gate.expected = p.Pin
	} else if !list.Bound {
		// Upgrades: keep the existing single credential unless the owner adds
		// or confirms a named phone. Never silently opt back into this path.
		gate.legacy = true
	} else {
		return nil, nil
	}
	return &id, gate
}
func (a *ui) approvePhone(e event) {
	s, p := e.source, e.who
	if a.srv != s || s == nil || p == nil || s.gate == nil || p.review == nil {
		return
	}
	s.lock.Lock()
	valid := !s.stopped && s.gate.pending == p && s.gate.expected == "" && s.current == nil
	s.lock.Unlock()
	if !valid {
		return
	}
	// This modal prompt can pump messages. Check source and pending socket
	// again before committing. No clipboard, audio or file action is enabled.
	prompt := "仅连接这台手机？\n\n" + p.name + "\n设备核对码：" + fileCode(p.devicePin) + "\n\n请和手机剪桥显示的设备核对码比对，一致才点“是”。以后选择这台手机就能直接重连；不会开启群组或自动收件。"
	a.reveal()
	accept := popup(a.hwnd, prompt, 0x124)
	if a.srv != s {
		return
	}
	mode := a.prefs.networkMode()
	s.lock.Lock()
	if s.stopped || s.gate.pending != p || s.gate.expected != "" || s.current != nil || s.gate.route != deviceRoute(mode) || a.listenID == nil {
		s.lock.Unlock()
		a.say("本次核对已失效，请在手机重新连接")
		return
	}
	message := "未批准这台手机；已暂停连接"
	if accept {
		next := a.book
		row := savedPhone{Pin: p.devicePin, Name: p.name, Token: a.listenID.Token}
		if mode == networkVPN {
			row.VPNPhone = a.prefs.VPNPhone
		}
		route, err := next.Routes[mode].remember(row)
		next.Routes[mode] = route
		if err != nil || !a.savePhones(next) {
			accept = false
			message = "无法安全保存设备，已停止配对"
		} else {
			s.gate.expected = p.devicePin
			s.gate.legacy = false
			a.newPhone = false
		}
	}
	p.review <- accept
	s.lock.Unlock()
	if !accept {
		a.pause()
		a.say(message)
	} else {
		a.say("设备核对成功，等待连接完成")
	}
}
func (a *ui) phoneConnected(p *peer) {
	mode := a.prefs.networkMode()
	row, ok := a.selectedPhone()
	if !ok || p.devicePin != row.Pin {
		return
	}
	row.Name = p.name
	if mode == networkVPN {
		row.VPNPhone = a.prefs.VPNPhone
	}
	now := time.Now().Unix()
	if row.Seen > 0 && now >= row.Seen && now-row.Seen < 60 {
		if old, _ := a.selectedPhone(); old.Name == row.Name && old.VPNPhone == row.VPNPhone {
			return
		}
	}
	row.Seen = now
	next := a.book
	if route, err := next.Routes[mode].remember(row); err == nil {
		next.Routes[mode] = route
		a.savePhones(next)
	}
}
func (a *ui) deviceMenu() {
	mode := a.prefs.networkMode()
	if mode >= networkInvalid || a.id == nil || a.bookBlocked || a.picking {
		a.say("请先检查连接方式和本机设备记录")
		return
	}
	list := a.book.Routes[mode]
	items := make([]menuItem, 0, len(list.Phones)+2)
	for _, phone := range list.Phones {
		selected := phone.Pin == list.Selected && !a.newPhone
		label := "未选"
		if selected {
			label = "已选 · 未连接"
			if a.srv != nil {
				label = "已选 · 等待手机"
				if a.active != nil && a.active == a.srv.active() && a.active.devicePin == phone.Pin {
					label = "已连接"
				}
			}
		} else if phone.Seen > 0 {
			label = "上次 " + time.Unix(phone.Seen, 0).Format("01/02 15:04")
		}
		name := strings.ReplaceAll(phone.Name, "&", "&&")
		items = append(items, menuItem{fmt.Sprintf("%s  ·  %s     %s", name, phone.Pin[:8], label), selected})
	}
	items = append(items, menuItem{"＋  添加手机（独立配对码）", false})
	current, has := list.selected()
	if has {
		items = append(items, menuItem{"移除所选手机 · " + strings.ReplaceAll(current.Name, "&", "&&"), false})
	}
	b := a.bound(devicesButton)
	pt := point{int32(a.scale(b.x)), int32(a.scale(b.y + b.h))}
	user.NewProc("ClientToScreen").Call(a.hwnd, uintptr(unsafe.Pointer(&pt)))
	choice := a.menu(items, pt)
	if choice < 0 || choice >= len(items) || a.prefs.networkMode() != mode || a.bookBlocked {
		return
	}
	if choice == len(list.Phones) {
		if len(list.Phones) >= phoneLimit {
			a.say("此线路已保存 16 台手机，请先移除一台")
			return
		}
		if !a.canSwitchPhone() {
			return
		}
		a.pause()
		a.newPhone = true
		a.start()
		if a.srv == nil {
			a.newPhone = false
			return
		}
		a.activate(qrButton)
		return
	}
	if choice > len(list.Phones) {
		if !has || !popup(a.hwnd, "移除「"+current.Name+"」的本线路配对？\n\n连接和传输将停止。其他设备不会自动接替。", 0x124) {
			return
		}
		if a.prefs.networkMode() != mode || a.book.Routes[mode].Selected != current.Pin {
			return
		}
		a.pause()
		next := a.book
		next.Routes[mode] = next.Routes[mode].forget()
		if !a.savePhones(next) {
			a.say("移除失败，连接已暂停")
			return
		}
		nextPrefs := a.prefs
		setDeviceGrant(&nextPrefs, mode, current.Pin, fileGrant{})
		if !a.savePrefs(nextPrefs) {
			a.say("已移除手机；旧文件授权记录未能清理")
			return
		}
		a.say("已移除手机，点「设备」选择或添加其他手机")
		return
	}
	picked := list.Phones[choice]
	if !a.newPhone && a.book.Routes[mode].Selected == picked.Pin {
		if a.srv == nil {
			a.start()
		}
		return
	}
	if !a.canSwitchPhone() || a.prefs.networkMode() != mode {
		return
	}
	if _, ok := a.book.Routes[mode].find(picked.Pin); !ok {
		return
	}
	a.pause()
	next := a.book
	next.Routes[mode].Selected = picked.Pin
	if !a.savePhones(next) {
		a.say("选择未保存，连接保持暂停")
		return
	}
	if mode == networkVPN && picked.VPNPhone != "" && picked.VPNPhone != a.prefs.VPNPhone {
		prefs := a.prefs
		prefs.VPNPhone = picked.VPNPhone
		if !a.savePrefs(prefs) {
			a.say("无法恢复所选手机的组网地址，连接保持暂停")
			return
		}
	}
	a.start()
}
func (a *ui) canSwitchPhone() bool {
	tx, rx := a.fileViews()
	if tx.ID == "" && rx.ID == "" && a.sound == nil {
		return true
	}
	return popup(a.hwnd, "切换手机会中断当前文件传输或音频，不会把它们转发给新设备。确定切换吗？", 0x124)
}
