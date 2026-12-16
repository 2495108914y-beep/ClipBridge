package main

import (
	"errors"
	"os"
)

func (a *ui) mutePath() string {
	return a.paths.stable.muteJournalPath()
}
func (a *ui) phoneOnly() bool { return a.audioMode() == audioDefault && !a.prefs.SoundLocalToo }
func (a *ui) checkMuteRecord() {
	_, err := os.Lstat(a.mutePath())
	a.muteRecoveryPending = !errors.Is(err, os.ErrNotExist)
}
func (a *ui) togglePhoneOnly() {
	if a.sound != nil || a.audioMode() != audioDefault || a.muteRecovering {
		return
	}
	next := a.prefs
	next.SoundLocalToo = !next.SoundLocalToo
	if a.savePrefs(next) {
		if next.SoundLocalToo {
			a.say("手机接收时，电脑也保持播放")
		} else {
			a.say("收听确认后尝试静音电脑；回环没声音会自动恢复")
		}
	}
}
func (a *ui) recoverMute() {
	if a.sound != nil || !a.muteRecoveryPending || a.muteRecovering {
		return
	}
	a.muteRecovering = true
	a.say("正在检查上次静音记录…")
	hwnd, queue, path := a.hwnd, a.audioQueue, a.mutePath()
	go func() {
		ok, err := recoverEndpointMute(path)
		state := "mute_recovery_none"
		if err != nil {
			state = "mute_recovery_failed"
		} else if ok {
			state = "mute_recovery_done"
		}
		queue <- audioNotice{state: state, err: err}
		post.Call(hwnd, appAudio, 0, 0)
	}()
}
func (a *ui) handleMuteRecovery(e audioNotice) bool {
	switch e.state {
	case "mute_recovery_done":
		a.muteRecovering = false
		a.checkMuteRecord()
		a.updateTray(1)
		a.say("已处理上次声音状态；你的手动改动会保留")
	case "mute_recovery_none":
		a.muteRecovering = false
		a.checkMuteRecord()
		a.updateTray(1)
		a.say("没有需要恢复的剪桥静音")
	case "mute_recovery_failed":
		a.muteRecovering = false
		a.checkMuteRecord()
		a.updateTray(1)
		if e.err != nil {
			a.addAudioDetail("恢复电脑声音：" + e.err.Error())
		}
		a.say("无法安全恢复；请在 Windows 的音量里检查静音")
	default:
		return false
	}
	return true
}
