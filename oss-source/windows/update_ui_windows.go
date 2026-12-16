package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"clipbridge.local/update"
	"golang.org/x/sys/windows"
)

const appUpdate = 0x8015

type updateResult struct {
	kind     string
	path     string
	manifest update.Manifest
	approved update.Candidate
	mirrored bool
	err      error
}
type windowsUpdateUI struct {
	configured, busy              bool
	usingMirror                   bool
	mirrorDraft, mirrorDraftLabel string
	mirrorDraftThirdParty         bool
	store                         windowsUpdateStore
	events                        chan updateResult
	cancel                        context.CancelFunc
	candidate                     update.Manifest
	approved                      update.Candidate
	staged                        string
	result                        string
}

func (a *ui) setupUpdates() {
	a.updater.events = make(chan updateResult, 4)
	a.reloadUpdateBinding()
}
func (a *ui) reloadUpdateBinding() {
	u := &a.updater
	var err error
	u.usingMirror = false
	local := a.paths.stable
	u.store, err = newWindowsUpdateStore(local)
	u.configured = err == nil
	if !u.configured {
		u.result = "正式更新源和公钥尚未绑定；本版不会尝试联网更新。"
		return
	}
	u.result = "官方源已就绪。检查和下载跟随 Windows 系统代理。"
	if a.prefs.UpdatePreferMirror {
		cfg, e := newWindowsUpdateStore(local, windowsMirrorPreference{a.prefs.UpdateMirror, true})
		if e != nil {
			u.result = "保存的镜像地址无效；目前仅使用官方线路。"
			return
		}
		u.store = cfg
		u.usingMirror = true
		u.result = "已启用首选镜像；线路均跟随 Windows 系统代理。"
	}
}
func (a *ui) updateRouteSet(mirror string, prefer bool) {
	u := &a.updater
	if u.busy || !u.configured {
		return
	}
	if prefer {
		if _, err := newWindowsUpdateStore(a.paths.stable, windowsMirrorPreference{mirror, true}); err != nil {
			u.result = "地址无效或与官方地址相同；请输入可信的公开 HTTPS 域名。"
			a.redraw()
			return
		}
	}
	next := a.prefs
	next.UpdateMirror = mirror
	next.UpdatePreferMirror = prefer
	if !a.savePrefs(next) {
		return
	}
	if u.staged == "" {
		u.candidate = update.Manifest{}
		u.approved = update.Candidate{}
	}
	u.mirrorDraft = ""
	u.mirrorDraftLabel = ""
	u.mirrorDraftThirdParty = false
	a.reloadUpdateBinding()
	a.redraw()
}
func (a *ui) pasteUpdateMirror() {
	u := &a.updater
	if u.busy || !u.configured {
		return
	}
	if !a.cb.tryOpen() {
		u.result = "剪贴板正忙，请稍后重试。"
		a.redraw()
		return
	}
	value, ok := clipboardText(1025)
	closeClipboard.Call()
	if !ok {
		u.result = "请先复制你信任的 HTTPS 镜像地址。"
		a.redraw()
		return
	}
	normalized, err := update.NormalizeMirrorChoice(strings.TrimSpace(value))
	if err != nil || normalized == "" {
		u.result = "镜像地址无效；只支持公开 HTTPS 域名和可选的单层路径。"
		a.redraw()
		return
	}
	a.setUpdateMirrorDraft(normalized)
}
func describeUpdateMirror(base string) (string, bool) {
	for _, preset := range update.MirrorPresets() {
		if preset.Base == base {
			return preset.Label, preset.ThirdParty
		}
	}
	return base, true // A custom address is treated as a third-party route.
}
func (u *windowsUpdateUI) setMirrorDraft(base, label string, thirdParty bool) {
	u.mirrorDraft, u.mirrorDraftLabel, u.mirrorDraftThirdParty = base, label, thirdParty
	u.result = "已预填地址，未启用，也未连接。下一步点击「首选镜像」。"
	if thirdParty {
		u.result = "已预填第三方地址，未启用。它可能看到 IP 与公开更新文件请求。"
	}
}
func (a *ui) setUpdateMirrorDraft(base string) {
	label, third := describeUpdateMirror(base)
	a.updater.setMirrorDraft(base, label, third)
	a.redraw()
}
func (a *ui) chooseUpdatePreset() {
	u := &a.updater
	if u.busy || !u.configured {
		return
	}
	values := update.MirrorPresets()
	var items []menuItem
	var choices []string
	for _, preset := range values {
		if preset.Base == "" {
			continue
		}
		items = append(items, menuItem{preset.Label, preset.Base == u.mirrorDraft || u.mirrorDraft == "" && preset.Base == a.prefs.UpdateMirror})
		choices = append(choices, preset.Base)
	}
	if len(choices) == 0 {
		return
	}
	pt := point{int32(a.scale(43)), int32(a.scale(313))}
	user.NewProc("ClientToScreen").Call(a.hwnd, uintptr(unsafe.Pointer(&pt)))
	n := a.menu(items, pt)
	if n < 0 || n >= len(choices) {
		return
	}
	a.setUpdateMirrorDraft(choices[n])
}
func (a *ui) activateUpdateMirror() {
	u := &a.updater
	if u.busy || !u.configured {
		return
	}
	base := u.mirrorDraft
	if base == "" {
		base = a.prefs.UpdateMirror
	}
	if base == "" {
		return
	}
	if u.usingMirror && base == a.prefs.UpdateMirror && u.mirrorDraft == "" {
		u.result = "该镜像已作为首选线路；只有点击检查或下载才会联网。"
		a.redraw()
		return
	}
	label, third := describeUpdateMirror(base)
	privacy := "此线路仅访问公开更新清单和更新包；不发送剪贴板、个人文件、声音或配对密钥。"
	if third {
		privacy = "该第三方可见连接 IP 和公开更新文件请求；看不到剪桥同步的文字、个人文件、声音或配对密钥。"
	}
	if !popup(a.hwnd, "启用「"+label+"」作为首选镜像？\r\n"+base+"\r\n"+privacy+"\r\n启用只保存设置，不会立即联网。", 0x124) {
		return
	}
	a.updateRouteSet(base, true)
}

func (a *ui) reportUpdate(kind string, fn func(context.Context) updateResult) {
	u := &a.updater
	if !u.configured || u.busy {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	u.cancel = cancel
	u.busy = true
	hwnd, queue := a.hwnd, u.events
	go func() {
		defer cancel()
		result := fn(ctx)
		result.kind = kind
		queue <- result
		post.Call(hwnd, appUpdate, 0, 0)
	}()
}
func (a *ui) checkUpdates() {
	if !a.updater.configured || a.updater.busy || a.updater.staged != "" {
		return
	}
	store := a.updater.store
	a.updater.candidate = update.Manifest{}
	a.updater.approved = update.Candidate{}
	a.updater.result = "正在检查经签名的发布信息…"
	a.reportUpdate("check", func(ctx context.Context) updateResult {
		cand, err := store.check(ctx)
		return updateResult{manifest: cand.Manifest, approved: cand, mirrored: cand.Source == update.MirrorSource, err: err}
	})
	a.redraw()
}
func (a *ui) downloadUpdate() {
	u := &a.updater
	if !u.configured || u.busy || u.candidate.Build <= windowsBuild || u.staged != "" {
		return
	}
	m, approved := u.candidate, u.approved
	line := "官方源"
	if approved.Source == update.MirrorSource {
		line = "自选镜像（不可用才切换官方）"
	}
	if !popup(a.hwnd, fmt.Sprintf("通过「%s」下载并验证 Windows 版 %s？它会保存为 ClipBridge-Update.exe。下载不会改动旧版；下一步可主动选择更新并重启。", line, m.Version), 0x124) {
		return
	}
	u.result = "正在下载和校验；原程序不会被覆盖。"
	store := u.store
	a.reportUpdate("download", func(ctx context.Context) updateResult {
		saved, err := store.stage(ctx, approved)
		return updateResult{path: saved.path, manifest: m, mirrored: saved.mirrored, err: err}
	})
	a.redraw()
}
func (a *ui) restartWithUpdate() {
	u := &a.updater
	if !u.configured || u.busy || u.staged == "" || u.candidate.Build <= windowsBuild {
		return
	}
	tx, rx := a.fileViews()
	if tx.ID != "" || rx.ID != "" || a.picking {
		u.result = "还有文件请求或传输，请先结束，再更新并重启。"
		a.redraw()
		return
	}
	if a.muteRecovering {
		u.result = "正在恢复电脑声音，请处理完再更新。"
		a.redraw()
		return
	}
	// This button is the explicit install approval. The UI thread does
	// not run a nested message loop during the bounded helper handshake,
	// so no new file picker/request can be locally approved mid-commit.
	// A newly arrived remote offer is unaccepted, not a transfer.
	u.busy = true
	if err := launchUpdateApply(u.staged, u.approved.Manifest); err != nil {
		u.busy = false
		u.result = messageUpdateError(err)
		if errors.Is(err, errAutoApply) {
			u.result = "无法启动安全替换；旧版保留。可重新验证后手动替换。"
		}
		a.redraw()
		return
	}
	// The helper waits for this exact parent to exit. Normal destruction
	// stops networking and audio and flushes settings/history first.
	destroy.Call(a.hwnd)
}
func (a *ui) copyUpdateFolder() {
	u := &a.updater
	if !u.configured || u.busy || u.staged == "" {
		return
	}
	m, path, store := u.approved.Manifest, u.staged, u.store
	u.result = "正在重新验签并验证保存的文件…"
	a.reportUpdate("folder", func(ctx context.Context) updateResult {
		if err := ctx.Err(); err != nil {
			return updateResult{err: err}
		}
		exe, err := os.Executable()
		if err != nil || filepath.Join(filepath.Dir(exe), windowsUpdateName) != path {
			return updateResult{err: errUpdateLocation}
		}
		g, err := guardInstalledUpdate(exe)
		if err != nil {
			return updateResult{err: err}
		}
		defer g.close()
		floor, err := store.floor()
		if err != nil {
			return updateResult{err: err}
		}
		key, err := releaseKey(windowsUpdateOrigin, windowsUpdatePublic64)
		if err != nil {
			return updateResult{err: err}
		}
		checked, err := update.Verify(m.SignedBytes(), key, update.WindowsTarget, windowsBuild, floor, time.Now())
		if err != nil {
			return updateResult{err: err}
		}
		if checked.NextFloor() != m.NextFloor() || checked.NextFloor() != floor {
			return updateResult{err: errUpdateChanged}
		}
		h, err := openCheckedUpdateHandle(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, false)
		if err != nil {
			return updateResult{err: err}
		}
		f := os.NewFile(uintptr(h), path)
		defer f.Close()
		if err = update.CheckArtifact(f, checked); err != nil {
			return updateResult{err: err}
		}
		if err = checkUpdatePE(f, checked.Size); err != nil {
			return updateResult{err: err}
		}
		return updateResult{path: g.dir}
	})
	a.redraw()
}
func messageUpdateError(err error) string {
	var dns *net.DNSError
	var timeout net.Error
	var tlsVerify *tls.CertificateVerificationError
	var badCert x509.UnknownAuthorityError
	var badHostname x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	var tlsAlert tls.AlertError
	var tlsHeader tls.RecordHeaderError
	switch {
	case errors.Is(err, errUpdateUnconfigured):
		return "尚未配置可信发布源，不能从程序内更新。"
	case errors.Is(err, update.ErrCurrent):
		return "当前没有较新的已签名版本。"
	case errors.Is(err, update.ErrRollback):
		return "拒绝较旧版本或相同版本的可疑更改。"
	case errors.Is(err, update.ErrClock):
		return "更新声明已过期，或 Windows 时间有误。"
	case errors.Is(err, update.ErrSignature) || errors.Is(err, update.ErrInvalid):
		return "发布声明或签名不可信，未下载或运行文件。"
	case errors.Is(err, update.ErrIntegrity) || errors.Is(err, errCandidatePE):
		return "下载文件校验失败，未发布或运行此文件。"
	case errors.Is(err, errUpdateLocation):
		return "请把剪桥放在本机可写普通文件夹；不支持网络盘、重解析路径。"
	case errors.Is(err, errUpdateExists):
		return "目录已有 ClipBridge-Update.exe，未覆盖。"
	case errors.Is(err, errUpdateChanged):
		return "已验证版本的本机状态变化，请重新检查。"
	case errors.Is(err, context.Canceled):
		return "已取消更新请求，旧版未被改动。"
	case errors.Is(err, update.ErrProxyAuth):
		return "Windows 代理或自动配置需要登录。剪桥未绕过代理。"
	case errors.Is(err, update.ErrProxyTimeout):
		return "Windows 代理连接或自动配置超时。未绕过代理。"
	case errors.Is(err, update.ErrProxyConfiguration):
		return "无法使用 Windows 系统代理。请在系统代理设置核对服务器或自动配置。"
	case errors.Is(err, update.ErrProxyTLS) || errors.As(err, &tlsVerify) || errors.As(err, &badCert) ||
		errors.As(err, &badHostname) || errors.As(err, &certInvalid) || errors.As(err, &tlsAlert) || errors.As(err, &tlsHeader):
		return "HTTPS 证书或 TLS 验证失败，未跳过安全检查。"
	case errors.As(err, &dns):
		return "无法解析代理或发布域名。请检查网络和 DNS。"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()):
		return "访问更新线路超时。请检查网络或系统代理后重试。"
	case errors.Is(err, update.ErrProxyTransport):
		return "无法通过 Windows 代理连接更新线路。未绕过代理。"
	case errors.Is(err, os.ErrPermission):
		return "更新目录不可写。请把剪桥移到当前用户可写的本机目录；不需要管理员权限。"
	case errors.Is(err, update.ErrSourceUnavailable):
		return "可信发布线路暂不可用。请稍后重试，或改选官方源。"
	case errors.Is(err, update.ErrFetch):
		return "线路未通过安全检查；没有绕过 TLS、签名或文件校验。"
	default:
		return "无法安全准备更新。旧版未改动；请检查目录权限或文件占用。"
	}
}
func (a *ui) applyUpdateResult(e updateResult) {
	u := &a.updater
	u.busy = false
	u.cancel = nil
	if e.err != nil {
		if e.kind == "download" && errors.Is(e.err, errUpdateChanged) {
			u.candidate = update.Manifest{}
			u.approved = update.Candidate{}
		}
		u.result = messageUpdateError(e.err)
		a.redraw()
		return
	}
	switch e.kind {
	case "check":
		u.candidate = e.manifest
		u.approved = e.approved
		if e.mirrored {
			u.result = "已从自选镜像获取并验签发布信息。"
		} else if u.usingMirror {
			u.result = "镜像暂不可用，已从官方获取并验签发布信息。"
		} else {
			u.result = "已从官方源验签发布信息。确认后，才下载同一版本。"
		}
	case "download":
		u.candidate = e.manifest
		u.staged = e.path
		if e.mirrored {
			u.result = "已从镜像下载并二次校验；旧版未修改。"
		} else if u.usingMirror {
			u.result = "已通过官方线路下载并校验；旧版未修改。"
		} else {
			u.result = "已通过官方线路下载并二次校验；旧版未修改。"
		}
	case "folder":
		// Give the user a plain path to paste into Explorer. Never dispatch
		// a shell association, even for a directory just checked by handle.
		if a.cb.write(e.path, false) {
			u.result = "更新目录已复制。可粘贴到资源管理器地址栏。"
		} else {
			u.result = "剪贴板暂不可用。请手动打开剪桥 EXE 所在目录。"
		}

	}
	a.redraw()
}
func (a *ui) stopUpdate() {
	if a.updater.cancel != nil {
		a.updater.cancel()
		a.updater.result = "正在取消；旧版不会被更改。"
		a.redraw()
	}
}
func (p *painter) updateSettings() {
	u := &p.updater
	p.button(backButton, "返回首页", false, false)
	p.text(23, 72, 512, 44, "版本更新", 27, 700, white)
	p.text(24, 118, 517, 32, "Windows x64 便携版 · 当前 "+windowsVersion, 14, 400, muted)
	p.panel(box{22, 153, 530, 180}, 16, card)
	status := "尚未绑定正式发布源"
	if u.configured {
		status = "官方发布 · 签名校验及版本保护"
	}
	p.text(42, 165, 478, 35, status, 19, 650, white)
	p.button(updateOfficialButton, "官方源", u.configured && !u.usingMirror, false)
	p.button(updateMirrorButton, "首选镜像", u.usingMirror, false)
	label := "未选镜像，当前使用官方源；可预填镜像。"
	if p.prefs.UpdateMirror != "" {
		title, _ := describeUpdateMirror(p.prefs.UpdateMirror)
		if u.usingMirror {
			label = "当前首选：" + title
		} else {
			label = "已保存：" + title + " · 未启用"
		}
	}
	if u.mirrorDraft != "" {
		label = "待启用：" + u.mirrorDraftLabel + " · 当前线路不变"
	}
	p.text(42, 246, 486, 27, label, 13, 400, muted)
	p.button(updatePresetButton, "选择预填地址", false, false)
	p.button(updatePasteMirrorButton, "粘贴自定义地址", false, false)
	p.button(updateClearMirrorButton, "清除镜像", false, true)
	p.panel(box{22, 349, 530, 287}, 16, card)
	info := "尚未取得可信更新信息"
	if u.candidate.Version != "" {
		info = fmt.Sprintf("待更新到 %s · %s", u.candidate.Version, byteSize(u.candidate.Size))
	}
	p.text(42, 359, 486, 35, info, 18, 650, white)
	p.button(updateCheckButton, "检查更新", u.configured, false)
	p.button(updateCancelButton, "取消本次操作", false, false)
	p.text(42, 451, 486, 27, "检查和下载跟随 Windows 系统代理，不静默绕过。", 13, 400, muted)
	p.text(42, 481, 486, 27, "仅在线路不可用时切换来源；安全校验失败就停止。", 13, 400, muted)
	p.button(updateDownloadButton, "下载并校验", u.candidate.Build > windowsBuild, false)
	p.button(updateFolderButton, "复制更新目录", false, false)
	p.button(updateExitButton, "更新并重启", u.staged != "", false)
	p.text(42, 579, 486, 25, "下载不改旧版；选「更新并重启」才替换，并保留旧版。", 13, 400, muted)
	p.text(26, 662, 519, 43, u.result, 14, 500, muted)
}
