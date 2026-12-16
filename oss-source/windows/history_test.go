package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestHistoryFilters(t *testing.T) {
	for _, v := range []string{"", "  ", "123456", "１２３４５６", "123 456", "密码 例子", "验证码123456", "Some bearer xyz", "CLIPBRIDGE://example", "Ab2casdf@56", "说明\x00尾部", "-----BEGIN PRIVATE KEY-----", "ghp_abcdefghijkl"} {
		if safeHistory(v) {
			t.Errorf("recorded sensitive synthetic sample %q", v)
		}
	}
	for _, v := range []string{"拍摄计划\n四号开机", "你好 🖇️", "16064700 字节", "release 1.2"} {
		if !safeHistory(v) {
			t.Errorf("filtered ordinary sample %q", v)
		}
	}
}
func TestHistoryKeepsNewest200(t *testing.T) {
	var list []historyItem
	now := time.Unix(400, 0)
	for i := 0; i < 350; i++ {
		list = addClip(list, fmt.Sprintf("制作草稿 #%d", i), i%2 == 0, now)
	}
	if len(list) != 200 || string(list[0].Text) != "制作草稿 #349" || !strings.HasSuffix(string(list[199].Text), "#150") {
		t.Fatal("wrong history ordering or bound")
	}
	newest := &list[0]
	update := addClip(list, string(newest.Text), true, now)
	if &update[0] != newest {
		t.Fatal("duplicate was stored")
	}
}
