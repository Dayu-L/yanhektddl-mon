package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// 测试运行目录约定:会起浏览器或落盘运行数据的用例统一在 build/tmp/ 下工作,
// 不在仓库根目录生成 browser_profile/、settings.json、ddl_data.json 等个人数据。
// 默认使用可跨轮保留的 build/tmp/test-runtime/sandbox(browser_profile/登录态等不丢),
// 需要干净初始状态的用例用 isolateFreshRuntime 拿一次性子目录。

// tempTestDir 在 build/tmp/ 下建一个唯一目录,用例结束自动清理。
func tempTestDir(t *testing.T, prefix string) string {
	t.Helper()
	root := filepath.Join("build", "tmp")
	if abs, err := filepath.Abs(root); err == nil {
		root = abs // Edge 的 --user-data-dir 必须给绝对路径
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("创建 %s 失败:%v", root, err)
	}
	dir, err := os.MkdirTemp(root, prefix+"-*")
	if err != nil {
		t.Fatalf("创建临时目录失败:%v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// testRuntimeRoot 返回跨轮保留的测试运行根目录 build/tmp/test-runtime(绝对路径)。
func testRuntimeRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join("build", "tmp", "test-runtime")
	if abs, err := filepath.Abs(root); err == nil {
		root = abs // Edge 的 --user-data-dir 必须给绝对路径
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("创建 %s 失败:%v", root, err)
	}
	return root
}

// isolateRuntime 把运行目录(base 与各数据文件路径)和各内存缓存指到跨轮保留的
// build/tmp/test-runtime/sandbox:浏览器 profile、会话 cookie、设置等数据在多次
// 测试之间保持(不需要每次重新登录/下载页面)。用例结束只恢复全局变量,不删数据。
func isolateRuntime(t *testing.T) string {
	t.Helper()
	return isolateRuntimeAt(t, filepath.Join(testRuntimeRoot(t), "sandbox"))
}

// isolateFreshRuntime 同 isolateRuntime,但用一次性目录并在结束时删除,
// 适合会改写 ddl_data.json / ignored.json 等数据文件、要求干净初始状态的单元测试。
func isolateFreshRuntime(t *testing.T) string {
	t.Helper()
	return isolateRuntimeAt(t, tempTestDir(t, "runtime"))
}

// isolateRuntimeAt 同 isolateRuntime,但指定目录(不自动删除,便于跨用例复用登录态)。
func isolateRuntimeAt(t *testing.T, dir string) string {
	t.Helper()
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs // Edge 的 --user-data-dir 必须给绝对路径
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建运行目录 %s 失败:%v", dir, err)
	}

	oldBase, oldProfile := base, profileDir
	oldData, oldSettings := dataJSON, settingsJSON
	oldMD, oldCSV := reportMD, reportCSV
	oldJar, oldLoaded, oldSaved := sessionJarState.jar, sessionJarState.loaded, sessionJarState.saved
	oldLogin := loginStatusData

	base = dir
	profileDir = filepath.Join(dir, "browser_profile")
	dataJSON = filepath.Join(dir, "ddl_data.json")
	settingsJSON = filepath.Join(dir, "settings.json")
	reportMD = filepath.Join(dir, "ddl_report.md")
	reportCSV = filepath.Join(dir, "ddl_report.csv")
	resetRuntimeCaches()

	t.Cleanup(func() {
		base, profileDir = oldBase, oldProfile
		dataJSON, settingsJSON = oldData, oldSettings
		reportMD, reportCSV = oldMD, oldCSV
		sessionJarState.mu.Lock()
		sessionJarState.jar, sessionJarState.loaded, sessionJarState.saved = oldJar, oldLoaded, oldSaved
		sessionJarState.mu.Unlock()
		loginStatusMu.Lock()
		loginStatusData = oldLogin
		loginStatusMu.Unlock()
		// sync.Once 用过就不能安全复制,统一重建而不是保存旧值
		settingsOnce = sync.Once{}
		settingsMu.Lock()
		settingsData = nil
		settingsMu.Unlock()
	})
	return dir
}

// resetRuntimeCaches 清掉进程内缓存(设置 / 会话罐 / 登录状态),
// 让用例像新进程一样从当前 base 重新读盘。
func resetRuntimeCaches() {
	settingsOnce = sync.Once{}
	settingsMu.Lock()
	settingsData = nil
	settingsMu.Unlock()
	sessionJarState.mu.Lock()
	sessionJarState.jar, sessionJarState.loaded, sessionJarState.saved = nil, false, ""
	sessionJarState.mu.Unlock()
	loginStatusMu.Lock()
	loginStatusData = nil
	loginStatusMu.Unlock()
}
