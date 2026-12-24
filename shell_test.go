package main

import "testing"

// hasArg 用于把 --quit 从单实例转交过来的命令行里挑出来。
func TestHasArg(t *testing.T) {
	if !hasArg([]string{"--days", "3", "--quit"}, "--quit") {
		t.Fatal("应当识别 --quit")
	}
	if hasArg([]string{"--fetch", "--notify"}, "--quit") {
		t.Fatal("不应误判")
	}
	if hasArg(nil, "--quit") {
		t.Fatal("空参数不应命中")
	}
}
