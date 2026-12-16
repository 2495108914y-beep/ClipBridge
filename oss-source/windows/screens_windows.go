package main

import (
	"fmt"
	"strings"
	"time"
)

const (
	screenHome = iota
	screenHistory
	screenSettings
	screenAudio
	screenNetwork
	screenUpdate
	historyRows = 8
)

func (a *ui) changeScreen(target int) {
	a.conceal()
	a.screen = target
	a.focus = 0
	a.hover = 0
	a.historySelection = -1
	a.historyPage = 0
	if target == screenHistory {
		a.say("仅显示剪桥本机历史；不会将旧内容发给手机")
	}
	if target == screenSettings {
		a.say("下次登录和本机留存，可分别设置")
	}
	if target == screenAudio {
		a.say("默认模式可开关仅手机播放；不会切换默认设备")
	}
	if target == screenNetwork {
		a.say("连接方式可选局域网直连或自建公网中继")
	}
	if target == screenHome {
		a.redraw()
	}
}
func (a *ui) extraButton(id int) {
	switch id {
	case backButton:
		a.changeScreen(screenHome)
	case aLoginButton:
		a.toggleLogin()
	case aResumeButton:
		a.toggleResume()
	case aFileAutoButton:
		a.toggleFileAuto()
	case aFolderButton:
		a.selectFolder()
	case aClearFolderButton:
		next := a.prefs
		next.ReceiveFolder = ""
		next.AutoReceive = [networkInvalid]fileGrant{}
		if a.savePrefs(next) {
			a.say("默认目录已取消；每次接收会打开另存为")
		}
	case aHistoryToggleButton:
		a.toggleHistory()
	case aWinHistoryButton:
		next := a.prefs
		next.WinHistory = !next.WinHistory
		if next.WinHistory && !popup(a.hwnd, "允许未标记、非疑似敏感的手机文本加入 Windows 本机 Win+V 历史？剪桥仍禁止把这些文本加入系统云剪贴板。请在 Windows 设置里另行开启系统剪贴板历史。", 0x124) {
			return
		}
		if a.savePrefs(next) {
			if next.WinHistory {
				a.say("将允许后续普通手机文本进入 Win+V")
			} else {
				a.say("已关闭后续手机文本进入 Win+V")
			}
		}
	case hPrevButton:
		a.historyPage--
		a.historySelection = -1
		a.redraw()
	case hNextButton:
		a.historyPage++
		a.historySelection = -1
		a.redraw()
	case hClearButton:
		a.wipeClips()
	case hDeleteButton:
		a.deleteClip()
	case hRestoreButton:
		a.restoreClip()
	case recopyButton:
		if a.lastReceived == "" {
			return
		}
		if a.cb.write(a.lastReceived, false) {
			a.say("已重新写入系统剪贴板，可 Ctrl+V")
		} else {
			a.say("剪贴板正忙，稍后可重试")
		}
	}
}
func aBool(v bool) string {
	if v {
		return "已开启"
	}
	return "已关闭"
}
func (a *ui) selectHistory(l uintptr) {
	x, y := int(int16(l)), int(int16(l>>16))
	if x < a.scale(33) || x >= a.scale(541) || y < a.scale(147) || y >= a.scale(147+historyRows*45) {
		return
	}
	for i := 0; i < historyRows; i++ {
		index := a.historyPage*historyRows + i
		if y >= a.scale(147+i*45) && y < a.scale(147+(i+1)*45) && index < len(a.clips) {
			a.historySelection = index
			a.redraw()
			return
		}
	}
}
func (p *painter) settings() {
	p.button(backButton, "返回首页", false, false)
	p.text(23, 71, 516, 41, "设置", 27, 700, white)
	p.text(23, 112, 365, 29, "登录启动、文件保存和本机历史分别设置。", 14, 400, muted)
	p.button(updateSettingsButton, "版本更新", false, false)
	p.panel(box{22, 156, 530, 150}, 15, card)
	p.text(41, 164, 320, 33, "Windows 登录启动", 18, 700, white)
	p.text(41, 196, 322, 28, "只给当前用户添加启动项，默认保持暂停。", 13, 400, muted)
	p.button(aLoginButton, aBool(p.runningAtLogin), p.runningAtLogin, false)
	p.text(41, 235, 275, 31, "登录时恢复原局域网同步", 16, 600, white)
	p.text(41, 264, 361, 28, "需先开启同步，只绑定已保存的原地址。", 13, 400, muted)
	p.button(aResumeButton, aBool(p.prefs.ResumeLAN), p.prefs.ResumeLAN, false)
	p.panel(box{22, 317, 530, 116}, 15, card)
	p.text(41, 322, 306, 29, "文件默认接收目录", 18, 700, white)
	dir := p.prefs.ReceiveFolder
	if dir == "" {
		dir = "尚未设置；收到文件后可用另存为。"
	}
	p.text(41, 350, 325, 24, dir, 13, 400, muted)
	p.text(41, 380, 355, 26, "自动接收文件", 16, 600, white)
	on, hint := p.ui.fileAutoHint()
	p.text(41, 405, 364, 22, hint, 12, 400, muted)
	p.button(aFileAutoButton, aBool(on), on, false)
	p.button(aFolderButton, "选择", false, false)
	p.button(aClearFolderButton, "清除", false, true)
	p.panel(box{22, 441, 530, 156}, 15, card)
	p.text(41, 451, 350, 33, "明文历史  ·  最近 200 条", 18, 700, white)
	p.text(41, 484, 356, 26, "本机明文保存，能读本机文件的人可能看到。", 13, 400, muted)
	p.button(aHistoryToggleButton, aBool(p.prefs.RememberPlainHistory), p.prefs.RememberPlainHistory, false)
	p.text(41, 520, 356, 31, "手机文本允许加入 Windows Win+V", 16, 600, white)
	p.text(41, 552, 386, 26, "独立于剪桥历史和 Windows 自身的历史开关。", 13, 400, muted)
	p.button(aWinHistoryButton, aBool(p.prefs.WinHistory), p.prefs.WinHistory, false)
	p.text(26, 618, 522, 34, p.note, 13, 400, muted)
}
func (p *painter) historyScreen() {
	p.button(backButton, "返回首页", false, false)
	p.text(23, 70, 264, 43, "本机历史", 27, 700, white)
	hint := fmt.Sprintf("%d / %d 条  ·  本机明文记录  ·  Ctrl+V 粘贴", len(p.clips), historyLimit)
	if !p.prefs.RememberPlainHistory {
		hint = "明文记录关闭；可在设置中手动开启。"
	}
	if p.plainHistoryError {
		hint = "明文历史读取异常；确认不再需要时可用「全清空」。"
	}
	p.text(23, 113, 518, 28, hint, 14, 400, muted)
	p.panel(box{22, 142, 530, 378}, 15, card)
	if len(p.clips) == 0 {
		p.label(box{41, 240, 487, 80}, "没有可恢复的历史", 17, 500, muted, 1)
	}
	for i := 0; i < historyRows; i++ {
		j := p.historyPage*historyRows + i
		if j >= len(p.clips) {
			break
		}
		item := p.clips[j]
		x, y := 34, 147+i*45
		if j == p.historySelection {
			p.panel(box{x, y, 505, 43}, 9, line)
		}
		origin := "本机"
		if item.FromPhone {
			origin = "手机"
		}
		t := time.Unix(item.At, 0)
		p.text(44, y+4, 125, 33, origin+"  "+t.Format("01-02 15:04"), 12, 600, mint)
		data := item.Text
		if len(data) > 320 {
			data = data[:320]
		}
		visible := strings.Join(strings.Fields(string(data)), " ")
		p.text(180, y+4, 342, 33, visible, 14, 500, white)
	}
	p.button(hPrevButton, "上一页", false, false)
	p.button(hNextButton, "下一页", false, false)
	p.text(196, 538, 48, 32, fmt.Sprintf("%d/%d", p.historyPage+1, max(1, (len(p.clips)+historyRows-1)/historyRows)), 13, 400, muted)
	p.button(hRestoreButton, "复制选中", true, false)
	p.button(hDeleteButton, "删单条", false, false)
	p.button(hClearButton, "全清空", false, false)
	p.text(26, 618, 520, 34, p.note, 13, 400, muted)
}
