package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestPlainHistoryClearUTF8AndPrivacyFilter(t *testing.T) {
	want := "制作分镜 🎬\r\n第二句\t台词 <不转义>"
	list := []historyItem{
		{[]byte(want), 200, true},
		{[]byte("password=should_not_be_written"), 100, false},
		{[]byte("CLIPBRIDGE://should-not-be-written"), 100, false},
		{[]byte("unsafe\x01control"), 100, false},
	}
	raw, err := encodePlainHistory(list)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("制作分镜 🎬")) || !bytes.Contains(raw, []byte("<不转义>")) ||
		bytes.Contains(raw, []byte("should")) || bytes.Contains(raw, []byte("unsafe")) {
		t.Fatal("unexpected plain UTF-8 content")
	}
	got, err := decodePlainHistory(raw)
	if err != nil || len(got) != 1 || got[0].At != 200 || !got[0].FromPhone ||
		string(got[0].Text) != want {
		t.Fatalf("plain history round-trip: %v, count %d", err, len(got))
	}
}

func TestPlainHistoryWorstCase200Entries(t *testing.T) {
	// Valid input of the maximum allowed text size whose JSON encoding
	// needs an escape on nearly every byte.
	sample := []byte("分镜 " + strings.Repeat("\\", maxText-len("分镜 ")))
	list := make([]historyItem, historyLimit)
	for i := range list {
		list[i] = historyItem{Text: sample, At: time.Now().Unix()}
	}
	raw, err := encodePlainHistory(list)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodePlainHistory(raw)
	if err != nil || len(got) != historyLimit || len(got[historyLimit-1].Text) != maxText {
		t.Fatalf("maximum 200 entries failed to round-trip (%d bytes in store, %d entries): %v", len(raw), len(got), err)
	}
	if _, err = encodePlainHistory(append(list, list[0])); err == nil {
		t.Fatal("wrote >200 records")
	}
}

func TestPlainHistoryRejectMalformed(t *testing.T) {
	for _, b := range [][]byte{
		[]byte("{\"version\":2,\"entries\":[]}"),
		[]byte("{\"version\":1,\"entries\":null}"),
		[]byte("{\"version\":1,\"entries\":[{\"text\": \"\xff\", \"unixSeconds\":0}]}"),
		[]byte("{\"version\":1,\"entries\":[]} {}"),
		[]byte("ciphered data\x00"),
		make([]byte, plainHistoryCap+1),
	} {
		if _, err := decodePlainHistory(b); err == nil {
			t.Fatal("admitted malformed history")
		}
	}
}
