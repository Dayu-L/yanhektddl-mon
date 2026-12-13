package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNormalizeSettings(t *testing.T) {
	ok := []Settings{
		{AutoCheck: true, CheckTime: "09:00", CloseBehavior: closeBehaviorTray},
		{AutoCheck: false, CheckTime: "00:00", CloseBehavior: closeBehaviorExit},
		{AutoCheck: true, CheckTime: "23:59", CloseBehavior: closeBehaviorExit},
	}
	for _, s := range ok {
		if _, err := normalizeSettings(s); err != nil {
			t.Errorf("normalizeSettings(%+v) 意外失败:%v", s, err)
		}
	}

	bad := []Settings{
		{CheckTime: "9:00", CloseBehavior: closeBehaviorTray},
		{CheckTime: "24:00", CloseBehavior: closeBehaviorTray},
		{CheckTime: "09:60", CloseBehavior: closeBehaviorTray},
		{CheckTime: "09:00", CloseBehavior: "minimize"},
	}
	for _, s := range bad {
		if _, err := normalizeSettings(s); err == nil {
			t.Errorf("normalizeSettings(%+v) 应当失败", s)
		}
	}
}

// 只验证读取路径与非法提交:不触发计划任务的创建/删除。
func TestSettingsPageAndAPI(t *testing.T) {
	srv := httptest.NewServer(newMux())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/settings")
	if err != nil {
		t.Fatalf("GET /settings 失败:%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET /settings 状态码 = %d", resp.StatusCode)
	}
	buf := new(bytes.Buffer)
	buf.ReadFrom(resp.Body)
	if !strings.Contains(buf.String(), "自动检测") {
		t.Fatalf("设置页内容异常")
	}
	// 只有一种扫描模式:设置页不该再有「深度扫描」入口
	for _, gone := range []string{"深度扫描", "deepScan", "deepMsg"} {
		if strings.Contains(buf.String(), gone) {
			t.Fatalf("设置页不该再出现 %q(浅扫/深扫已合并为全量扫描)", gone)
		}
	}

	resp2, err := http.Get(srv.URL + "/api/settings")
	if err != nil {
		t.Fatalf("GET /api/settings 失败:%v", err)
	}
	defer resp2.Body.Close()
	var got Settings
	if err := json.NewDecoder(resp2.Body).Decode(&got); err != nil {
		t.Fatalf("解析设置失败:%v", err)
	}
	if !validCheckTime(got.CheckTime) {
		t.Fatalf("返回的检测时间无效:%q", got.CheckTime)
	}

	body := strings.NewReader(`{"auto_check":true,"check_time":"25:00","close_behavior":"tray"}`)
	resp3, err := http.Post(srv.URL+"/api/settings", "application/json", body)
	if err != nil {
		t.Fatalf("POST /api/settings 失败:%v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法时间应返回 400,实际 %d", resp3.StatusCode)
	}
}

// 设置页 UI 回归:删掉「深度扫描」一节的脚本后,页面仍能正常渲染并保存。
// 用真实浏览器跑,能挡住"删代码删出语法错误"这类只在浏览器里暴露的问题。
func TestSettingsUIE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过浏览器用例")
	}
	withTempSettings(t)
	srv := httptest.NewServer(newMux())
	defer srv.Close()

	s, err := openBrowser(false)
	if err != nil {
		t.Skipf("无法启动测试浏览器:%v", err)
	}
	defer s.close()
	if err := s.navigate(srv.URL+"/settings", 0); err != nil {
		t.Fatalf("打开设置页失败:%v", err)
	}

	// 页面脚本跑到能读到已有设置(说明没有语法错误/早期异常)
	if out := waitEval(t, s, `(async () => {
		const r = await fetch('/api/settings', {cache: 'no-store'});
		const d = await r.json();
		return document.getElementById('save') && d.check_time ? 'ok' : '';
	})()`, 20*time.Second); out != "ok" {
		t.Fatalf("设置页未就绪:%q", out)
	}

	// 浅扫/深扫合并后不该再有深度扫描入口
	if out, _ := s.eval(`String(document.getElementById('deepScan') === null &&
		document.getElementById('deepMsg') === null)`); out != "true" {
		t.Fatalf("设置页仍有深度扫描入口:%q", out)
	}

	// 点保存应真的落到 /api/settings 并给出成功提示
	if _, err := s.eval(`(() => { document.getElementById('save').click(); return 'ok'; })()`); err != nil {
		t.Fatalf("点击保存失败:%v", err)
	}
	if out := waitEval(t, s, `(() => {
		const m = document.getElementById('status');
		return m && m.textContent.indexOf('已保存') >= 0 ? m.textContent : '';
	})()`, 15*time.Second); !strings.Contains(out, "已保存") {
		t.Fatalf("保存后未提示成功:%q", out)
	}
}
