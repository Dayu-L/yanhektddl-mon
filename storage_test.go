package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 落盘优先级:程序目录可写时写程序目录;不可写时回退到 %LOCALAPPDATA%\YanhektDDL。
func TestStorageWriteFallback(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	oldBase := base
	t.Cleanup(func() { base = oldBase })

	// 用一个普通文件当 base,制造「程序目录不可写」
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	base = blocker

	want := struct {
		N int `json:"n"`
	}{N: 7}
	if err := saveJSON(dataPaths("state.json"), want); err != nil {
		t.Fatalf("回退写入失败:%v", err)
	}
	alt := filepath.Join(local, "YanhektDDL", "state.json")
	if _, err := os.Stat(alt); err != nil {
		t.Fatalf("应写到回退路径 %s:%v", alt, err)
	}
	var got struct {
		N int `json:"n"`
	}
	if !loadJSON(dataPaths("state.json"), &got) || got.N != 7 {
		t.Fatalf("应能从回退路径读回,实际 %+v", got)
	}
	// 原子写不留临时文件
	if _, err := os.Stat(alt + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("原子写不应遗留 .tmp 文件:%v", err)
	}
}

// 首选文件存在但损坏时按空处理,不能悄悄去读回退目录里的旧文件。
func TestStorageCorruptPrimaryDoesNotFallBack(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	oldBase := base
	base = t.TempDir()
	t.Cleanup(func() { base = oldBase })

	altDir := filepath.Join(local, "YanhektDDL")
	if err := os.MkdirAll(altDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "state.json"), []byte(`{"n":9}`), 0o644); err != nil {
		t.Fatal(err)
	}
	primary := filepath.Join(base, "state.json")
	if err := os.WriteFile(primary, []byte(`{ 坏掉的 json`), 0o644); err != nil {
		t.Fatal(err)
	}

	var got struct {
		N int `json:"n"`
	}
	if loadJSON(dataPaths("state.json"), &got) {
		t.Fatalf("首选文件损坏应按空处理,实际读到 %+v", got)
	}
}
