package main

// 本地 JSON 文件的统一读写策略。
//
// 程序里有多份「程序目录优先、不可写时回退到 %LOCALAPPDATA%\YanhektDDL」
// 的小状态文件(settings / ignored / autologin_state / login_status)。
// 过去每个文件各自拼回退路径、各自写一遍「临时文件 + 改名」,还分出
// 有的原子写、有的直接写。集中到这里以后:
//   - 回退位置只有一种拼法(localDataDir);
//   - 读盘只认第一个存在的文件,内容损坏按空处理(不悄悄读旧回退文件);
//   - 落盘统一原子写(先写 .tmp 再改名),写不进首选路径才试回退路径。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// localDataDir 是程序目录不可写时的回退目录,不存在时返回空串。
func localDataDir() string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return ""
	}
	return filepath.Join(local, "YanhektDDL")
}

// dataPaths 返回数据文件的候选路径(程序目录优先,本地应用数据目录兜底)。
func dataPaths(name string) []string {
	paths := make([]string, 0, 2)
	if base != "" {
		paths = append(paths, filepath.Join(base, name))
	}
	if dir := localDataDir(); dir != "" {
		paths = append(paths, filepath.Join(dir, name))
	}
	return paths
}

// readFileFirst 读第一个成功打开的候选文件。
func readFileFirst(paths []string) ([]byte, bool) {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if b, err := os.ReadFile(p); err == nil {
			return b, true
		}
	}
	return nil, false
}

// loadJSON 从候选路径里的第一个可读文件解析 JSON。
// 返回是否成功读到并解析;文件缺失或内容损坏都返回 false。
func loadJSON(paths []string, v any) bool {
	b, ok := readFileFirst(paths)
	if !ok {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// writeFileAtomic 写临时文件再改名,避免进程中途退出留下半个文件。
func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// writeFileAnyPath 依次尝试候选路径,返回最后一次失败原因。
func writeFileAnyPath(paths []string, b []byte) error {
	var lastErr error
	for _, p := range paths {
		if p == "" {
			continue
		}
		if err := writeFileAtomic(p, b); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的数据文件位置")
	}
	return lastErr
}

// saveJSON 序列化并原子写入候选路径(两空格缩进 + 结尾换行,便于人工查看)。
func saveJSON(paths []string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAnyPath(paths, append(b, '\n'))
}
