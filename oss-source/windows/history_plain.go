package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode"
	"unicode/utf8"
)

const (
	plainHistoryName = "history-plain.txt"
	// 200 * 64 KiB with JSON escapes for newlines, quotes or separators.
	plainHistoryCap = 27 << 20
)

type plainHistoryRow struct {
	Text      string `json:"text"`
	At        int64  `json:"unixSeconds"`
	FromPhone bool   `json:"fromPhone"`
}
type plainHistoryDocument struct {
	Version int               `json:"version"`
	Entries []plainHistoryRow `json:"entries"`
}

func safePlainHistory(text string) bool {
	if !safeHistory(text) {
		return false
	}
	// Keep the file readable and cap the UTF-8 expansion from JSON escapes.
	for _, r := range text {
		if unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n' {
			return false
		}
	}
	return true
}

func encodePlainHistory(items []historyItem) ([]byte, error) {
	if len(items) > historyLimit {
		return nil, errors.New("plain history too long")
	}
	d := plainHistoryDocument{Version: 1, Entries: make([]plainHistoryRow, 0, len(items))}
	for _, item := range items {
		text := string(item.Text)
		if safePlainHistory(text) {
			d.Entries = append(d.Entries, plainHistoryRow{text, item.At, item.FromPhone})
		}
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(d); err != nil || b.Len() > plainHistoryCap {
		return nil, errors.New("plain history could not be encoded")
	}
	return b.Bytes(), nil
}

func decodePlainHistory(b []byte) ([]historyItem, error) {
	if len(b) > plainHistoryCap || !utf8.Valid(b) {
		return nil, errors.New("plain history exceeds size limit or isn't UTF-8")
	}
	var d plainHistoryDocument
	if json.Unmarshal(b, &d) != nil || d.Version != 1 || d.Entries == nil || len(d.Entries) > historyLimit {
		return nil, errors.New("invalid plain history")
	}
	items := make([]historyItem, 0, len(d.Entries))
	for _, e := range d.Entries {
		if safePlainHistory(e.Text) {
			items = append(items, historyItem{[]byte(e.Text), e.At, e.FromPhone})
		}
	}
	return items, nil
}
