package main

import (
	"strings"
	"time"
	"unicode"
)

const historyLimit = 200

type historyItem struct {
	Text      []byte
	At        int64
	FromPhone bool
}

// Best effort, not a complete secrets detector. Excludes known credential
// markers, six-to-eight digit-like verification codes, high-entropy-looking
// single tokens and privacy tags detected by the OS.
func safeHistory(text string) bool {
	if !permitted(text) {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, s := range []string{"password", "passphrase", "passwd", "pwd=", "secret", "api_key", "api-key", "api key", "bearer ", "private key", "recovery code", "access token", "otp", "token", "验证码", "一次性代码", "密码", "私钥", "口令", "密钥", "恢复码", "助记词", "ghp_", "github_pat_", "xoxb-", "sk-", "akia"} {
		if strings.Contains(lower, s) {
			return false
		}
	}
	digit, other, letter := 0, 0, 0
	gap := false
	for _, r := range trimmed {
		if unicode.IsDigit(r) {
			digit++
		} else if unicode.IsSpace(r) {
			gap = true
		} else if unicode.IsLetter(r) {
			letter++
		} else {
			other++
		}
	}
	if digit >= 4 && digit <= 10 && letter == 0 && other == 0 {
		return false
	}
	if !gap && len(trimmed) >= 8 && len(trimmed) <= 512 && ((digit >= 1 && letter >= 1) && (len(trimmed) >= 20 || other > 0) || hasJWTPrefix(trimmed)) {
		return false
	}
	return true
}
func hasJWTPrefix(s string) bool { return strings.HasPrefix(s, "eyJ") && strings.Count(s, ".") >= 2 }
func addClip(list []historyItem, text string, fromPhone bool, now time.Time) []historyItem {
	if !safeHistory(text) {
		return list
	}
	if len(list) > 0 && string(list[0].Text) == text {
		return list
	}
	next := make([]historyItem, 1, min(len(list)+1, historyLimit))
	next[0] = historyItem{[]byte(text), now.Unix(), fromPhone}
	return append(next, list[:min(len(list), historyLimit-1)]...)
}
