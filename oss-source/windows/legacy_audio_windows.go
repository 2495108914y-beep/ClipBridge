package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Read-only help for previous 1.4 users. This program has no driver installer
// and no Windows default output setter, and never deletes the 1.4 journal.
type legacyAudioRecord struct {
	Version int
	Plan    struct {
		Target, Console, Multimedia string
		Touched                     uint8
	}
}

func readLegacyAudioRoute(path string) (legacyAudioRecord, error) {
	var rec legacyAudioRecord
	b, err := limited(path, 64<<10)
	if err != nil {
		return rec, err
	}
	data, err := transform(b, false)
	if err != nil {
		return rec, err
	}
	defer clear(data)
	if err = json.Unmarshal(data, &rec); err != nil {
		return rec, err
	}
	if rec.Version != 1 || rec.Plan.Touched > 3 || !routeIDOK(rec.Plan.Target) || !routeIDOK(rec.Plan.Console) || !routeIDOK(rec.Plan.Multimedia) {
		return rec, errors.New("旧版音频恢复记录不完整")
	}
	return rec, nil
}
func legacyAudioHelp(path string) (string, error) {
	rec, err := readLegacyAudioRoute(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if rec.Plan.Touched == 0 {
		return "", nil
	}
	var hints []string
	err = useAudioCOM(func() error {
		en, e := openEnumerator()
		if e != nil {
			return e
		}
		defer en.call(2)
		plan := rec.Plan
		names := map[string]string{}
		e = eachActiveRender(en, func(dev *iface, id string) (bool, error) {
			if id != plan.Console && id != plan.Multimedia {
				return false, nil
			}
			if d, e := describeEndpoint(dev, id); e == nil {
				names[id] = d.Name
			}
			return false, nil
		})
		if e != nil {
			return e
		}
		var errs error
		for _, item := range []struct {
			role renderRole
			old  string
		}{{consoleRole, plan.Console}, {multimediaRole, plan.Multimedia}} {
			if plan.Touched&(1<<item.role) == 0 || item.old == plan.Target {
				continue
			}
			cur, e := getDefaultID(en, item.role)
			if e != nil {
				errs = errors.Join(errs, e)
				continue
			}
			if cur != plan.Target {
				continue
			}
			old := names[item.old]
			if old == "" {
				old = "先前设备未启用，请手动选常用扬声器"
			}
			hints = append(hints, fmt.Sprintf("旧版%s输出：%s", item.role, old))
		}
		return errs
	})
	return strings.Join(hints, "\n"), err
}
func (a *ui) checkLegacyAudio() {
	if a.legacyChecking {
		return
	}
	a.legacyChecking = true
	hwnd, queue := a.hwnd, a.audioQueue
	path := a.paths.stable.legacyOutputPath()
	go func() {
		help, err := legacyAudioHelp(path)
		queue <- audioNotice{state: "legacy_checked", text: help, err: err}
		post.Call(hwnd, appAudio, 0, 0)
	}()
}
