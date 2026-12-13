package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// 新装默认就开自动登录(真正的开关是有没有填凭据,见 autologin.go)。
func TestDefaultSettingsAutoLogin(t *testing.T) {
	d := defaultSettings()
	if !d.AutoLogin {
		t.Fatal("新装用户的默认设置应开启自动登录")
	}
	if d.SchoolSid != "" || d.PasswordEnc != "" {
		t.Fatalf("默认不该带任何凭据:%+v", d)
	}
	if sid, pwd, ok := autoLoginCreds(); ok || sid != "" || pwd != "" {
		t.Fatalf("没有凭据时不能认为自动登录可用:(%q,%q,%v)", sid, pwd, ok)
	}
}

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

// 登录向导页的「用学号密码自动登录」:填两项才存、只填一项不落盘、存的密码是密文。
// 只调页面里的 saveCreds(),不点「开始登录」—— 否则会真的触发一次统一身份认证提交。
func TestLoginCredsUIE2E(t *testing.T) {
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
	if err := s.navigate(srv.URL+"/login", 0); err != nil {
		t.Fatalf("打开登录页失败:%v", err)
	}
	if out := waitEval(t, s, `String(!!(document.getElementById('sid') &&
		document.getElementById('pwd') && document.getElementById('credHint')))`, 15*time.Second); out != "true" {
		t.Fatalf("登录页缺少学号/密码输入框:%q", out)
	}

	// 只填学号:不该落盘,也不该启用
	if out := waitEval(t, s, `(async () => {
		document.getElementById('sid').value = '1120231337';
		document.getElementById('pwd').value = '';
		const r = await saveCreds();
		return JSON.stringify(r);
	})()`, 15*time.Second); !strings.Contains(out, `"enabled":false`) || !strings.Contains(out, `"partial":true`) {
		t.Fatalf("只填学号应判为部分填写:%s", out)
	}
	if cur := currentSettings(); cur.SchoolSid != "" || cur.PasswordEnc != "" {
		t.Fatalf("只填一项时不该落盘,实际 %+v", cur)
	}

	// 两项都填:存进设置,且密码是密文
	out := waitEval(t, s, `(async () => {
		document.getElementById('sid').value = ' 1120231337 ';
		document.getElementById('pwd').value = 'pw-for-test';
		const r = await saveCreds();
		return JSON.stringify(r) + '|' + document.getElementById('pwd').value;
	})()`, 20*time.Second)
	if !strings.Contains(out, `"enabled":true`) {
		t.Fatalf("两项都填应启用自动登录:%s", out)
	}
	if !strings.HasSuffix(out, "|") {
		t.Fatalf("保存后应清空密码框,实际 %q", out)
	}

	// 回到进程视角核对落盘结果(重新读盘,不走内存缓存)
	settingsOnce = sync.Once{}
	cur := currentSettings()
	if cur.SchoolSid != "1120231337" {
		t.Fatalf("学号应去掉首尾空白后保存,实际 %q", cur.SchoolSid)
	}
	if !cur.AutoLogin {
		t.Fatal("应写入 auto_login=true")
	}
	if cur.PasswordEnc == "" || strings.Contains(cur.PasswordEnc, "pw-for-test") {
		t.Fatalf("密码必须是密文,实际 %q", cur.PasswordEnc)
	}
	if sid, pwd, ok := autoLoginCreds(); !ok || sid != "1120231337" || pwd != "pw-for-test" {
		t.Fatalf("保存的凭据应能解出来,实际 (%q,%q,%v)", sid, pwd, ok)
	}
}

// 「立即测试」必须先落盘再试登:表单里刚敲的学号密码没点保存也要算数,
// 否则会白报「还没保存学号」(设置页读的是磁盘上的配置)。
// 用例把 /api/autologin 打桩,避免真的拿假密码去撞学校认证。
func TestAutoLoginTestSavesFirstUIE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过浏览器用例")
	}
	withTempSettings(t)
	if err := writeSettings(defaultSettings()); err != nil {
		t.Fatalf("写初始设置失败:%v", err)
	}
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

	// 只填表单,不点「保存设置」,直接点「立即测试」;/api/autologin 换成桩
	out := waitEval(t, s, `(async () => {
		const orig = window.fetch;
		window.__calls = [];
		window.fetch = async (url, opt) => {
			const u = String(url);
			if (u.indexOf('/api/autologin') >= 0) {
				window.__calls.push('autologin');
				return new Response(JSON.stringify({ok: true, message: '测试桩'}),
					{status: 200, headers: {'content-type': 'application/json'}});
			}
			if (u.indexOf('/api/settings') >= 0 && opt && opt.method === 'POST') {
				window.__calls.push('settings');
			}
			return orig(url, opt);
		};
		// 故意先把开关关掉:点「立即测试」应自己打开它,而不是变成哑按钮
		const box = document.getElementById('autoLogin');
		if (box.checked) { box.checked = false; box.dispatchEvent(new Event('change')); }
		document.getElementById('schoolSid').value = '1120231337';
		document.getElementById('schoolPwd').value = 'pw-ui-test';
		document.getElementById('testAutoLogin').click();
		for (let i = 0; i < 100; i++) {
			if (window.__calls.indexOf('autologin') >= 0) break;
			await new Promise(r => setTimeout(r, 100));
		}
		return JSON.stringify({calls: window.__calls,
			on: document.getElementById('autoLogin').checked,
			msg: document.getElementById('autoLoginMsg').textContent});
	})()`, 30*time.Second)

	if !strings.Contains(out, `"settings","autologin"`) {
		t.Fatalf("应先存设置再试登(顺序也要对),实际 %s", out)
	}
	// 开关关着时点一下也要能测(按钮不该是哑的),并且开关被自动打开
	if !strings.Contains(out, `"on":true`) {
		t.Fatalf("开关关着时点「立即测试」应自动打开,实际 %s", out)
	}

	// 进程视角:凭据真的落盘了
	settingsOnce = sync.Once{}
	cur := currentSettings()
	if cur.SchoolSid != "1120231337" {
		t.Fatalf("点「立即测试」应顺手把学号存下来,实际 %q", cur.SchoolSid)
	}
	if !cur.AutoLogin {
		t.Fatal("点「立即测试」时应把自动登录开关一起存下来")
	}
	if cur.PasswordEnc == "" || strings.Contains(cur.PasswordEnc, "pw-ui-test") {
		t.Fatalf("密码必须是密文,实际 %q", cur.PasswordEnc)
	}
	if sid, pwd, ok := autoLoginCreds(); !ok || sid != "1120231337" || pwd != "pw-ui-test" {
		t.Fatalf("保存的凭据应能解出来,实际 (%q,%q,%v)", sid, pwd, ok)
	}
}
