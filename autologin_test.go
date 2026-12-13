package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// 自动登录里与浏览器无关的部分(页面状态解析、凭据合并、凭据加密)都是纯逻辑,
// 用单测盯住;真正起浏览器填表的部分只能靠 `--fetch --visible` 现场验。

func TestClassifyLoginProbe(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantState string
		wantErr   string
	}{
		{"业务页就绪", `{"state":"ready"}`, "ready", ""},
		{"登录表单", `{"state":"login","err":""}`, "login", ""},
		{"密码被拒", `{"state":"login","err":"  用户名或密码错误 "}`, "login", "用户名或密码错误"},
		{"要验证码", `{"state":"captcha"}`, "captcha", ""},
		{"还在跳转", `{"state":"away","url":"https://zy-identity.bit.edu.cn/x"}`, "away", ""},
		{"空串", ``, "", ""},
		{"不是 JSON", `<html>502</html>`, "", ""},
	}
	for _, c := range cases {
		gotState, gotErr := classifyLoginProbe(c.raw)
		if gotState != c.wantState || gotErr != c.wantErr {
			t.Errorf("%s: classifyLoginProbe(%q) = (%q,%q), want (%q,%q)",
				c.name, c.raw, gotState, gotErr, c.wantState, c.wantErr)
		}
	}
}

func TestClassifyLoginFill(t *testing.T) {
	if ok, _ := classifyLoginFill(`{"ok":true,"via":"button"}`); !ok {
		t.Error("ok=true 应判定为填表成功")
	}
	ok, why := classifyLoginFill(`{"ok":false,"why":"找不到账号或密码输入框"}`)
	if ok || why != "找不到账号或密码输入框" {
		t.Errorf("失败分支解析错误: ok=%v why=%q", ok, why)
	}
	if ok, why := classifyLoginFill("not json"); ok || why == "" {
		t.Errorf("非 JSON 应返回失败且有说明: ok=%v why=%q", ok, why)
	}
}

// loginFillJS 必须把凭据当 JSON 字面量嵌进去,否则密码里的引号/反斜杠
// 会破坏整段 JS(轻则填错,重则脚本失效却看不出来)。
func TestLoginFillJSEscapesCredentials(t *testing.T) {
	pwd := `p"w\d<测试>&'`
	js := loginFillJS("1120231337", pwd)
	const marker = "const PWD = "
	i := strings.Index(js, marker)
	if i < 0 {
		t.Fatal("生成的 JS 里找不到 PWD 常量")
	}
	rest := js[i+len(marker):]
	end := strings.Index(rest, ";\n")
	if end < 0 {
		t.Fatal("PWD 常量没有正常结束")
	}
	var got string
	if err := json.Unmarshal([]byte(strings.TrimSpace(rest[:end])), &got); err != nil {
		t.Fatalf("PWD 字面量不是合法 JSON: %v (%q)", err, rest[:end])
	}
	if got != pwd {
		t.Errorf("密码往返变形: got %q, want %q", got, pwd)
	}
	if strings.Contains(rest[:end], "<") {
		t.Error("密码字面量里不应出现裸 <(JSON 转义应将其写成 \\u003c)")
	}
}

func TestApplyCredentials(t *testing.T) {
	old := Settings{PasswordEnc: "OLD"}

	// 留空 = 沿用旧密文(改检测时间不能把密码抹掉)
	got, err := applyCredentials(old, Settings{SchoolSid: "1120231337"}, "", false)
	if err != nil {
		t.Fatalf("applyCredentials 出错: %v", err)
	}
	if got.PasswordEnc != "OLD" {
		t.Errorf("留空时应沿用旧密文, got %q", got.PasswordEnc)
	}

	// 填了新密码 = 换密文,且不是明文
	got, err = applyCredentials(old, Settings{}, "Pa55word", false)
	if err != nil {
		t.Fatalf("applyCredentials 出错: %v", err)
	}
	if got.PasswordEnc == "" || got.PasswordEnc == "Pa55word" || got.PasswordEnc == "OLD" {
		t.Errorf("新密码应被加密替换, got %q", got.PasswordEnc)
	}
	if back, err := unprotectSecret(got.PasswordEnc); err != nil || back != "Pa55word" {
		t.Errorf("密文解不开: back=%q err=%v", back, err)
	}

	// 勾选清除
	got, err = applyCredentials(old, Settings{}, "", true)
	if err != nil {
		t.Fatalf("applyCredentials 出错: %v", err)
	}
	if got.PasswordEnc != "" {
		t.Errorf("清除后不应留密文, got %q", got.PasswordEnc)
	}
}

func TestSettingsViewHidesPassword(t *testing.T) {
	b, err := json.Marshal(Settings{AutoLogin: true, SchoolSid: "1120231337", PasswordEnc: "CIPHER"}.view())
	if err != nil {
		t.Fatalf("序列化设置视图失败: %v", err)
	}
	s := string(b)
	if strings.Contains(s, "CIPHER") || strings.Contains(s, "password_enc") {
		t.Errorf("设置视图泄漏了密文: %s", s)
	}
	var v SettingsView
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	if !v.HasPassword || v.SchoolSid != "1120231337" || !v.AutoLogin {
		t.Errorf("视图字段不对: %+v", v)
	}
}

func TestNormalizeAutoLogin(t *testing.T) {
	base := Settings{CheckTime: "09:00", CloseBehavior: closeBehaviorTray}

	// 关闭时不需要凭据
	if _, err := normalizeSettings(base); err != nil {
		t.Errorf("未开启自动登录时不该要求凭据: %v", err)
	}

	on := base
	on.AutoLogin = true
	if _, err := normalizeSettings(on); err == nil {
		t.Error("开了自动登录却没学号,应当报错")
	}

	on.SchoolSid = " 1120231337 "
	on.PasswordEnc = "CIPHER"
	got, err := normalizeSettings(on)
	if err != nil {
		t.Errorf("凭据齐全时不该报错: %v", err)
	}
	if got.SchoolSid != "1120231337" {
		t.Errorf("学号应去掉首尾空白, got %q", got.SchoolSid)
	}
}

func TestSecretRoundTrip(t *testing.T) {
	enc, err := protectSecret("带中文的密码 with space")
	if err != nil {
		t.Skipf("当前环境不支持凭据加密: %v", err)
	}
	if enc == "" {
		t.Fatal("加密结果为空")
	}
	back, err := unprotectSecret(enc)
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	if back != "带中文的密码 with space" {
		t.Errorf("往返不一致: %q", back)
	}
	if _, err := unprotectSecret("这不是 base64"); err == nil {
		t.Error("损坏的密文应当报错")
	}
}

// 凭据不可用时必须报出具体原因:四种情况全报同一句话,会把「DPAPI 解密失败」
// 误当成「没填密码」,用户怎么重填都没用(换过机器/Windows 账户就会踩到)。
func TestAutoLoginCredProblem(t *testing.T) {
	_ = currentSettings() // 先把磁盘那份读进缓存,再直接覆盖它(不走 saveSettings:那会动计划任务)
	settingsMu.Lock()
	old := *settingsData
	settingsMu.Unlock()
	t.Cleanup(func() {
		settingsMu.Lock()
		*settingsData = old
		settingsMu.Unlock()
	})

	set := func(s Settings) string {
		settingsMu.Lock()
		*settingsData = s
		settingsMu.Unlock()
		return autoLoginCredProblem()
	}

	base := Settings{CheckTime: "09:00", CloseBehavior: closeBehaviorTray}
	if why := set(base); why != autoLoginHintOff {
		t.Errorf("开关关闭时应提示开关, got %q", why)
	}

	on := base
	on.AutoLogin = true
	if why := set(on); !strings.Contains(why, "学号") {
		t.Errorf("缺学号时提示应指向学号, got %q", why)
	}

	on.SchoolSid = "1120231337"
	if why := set(on); !strings.Contains(why, "密码") || strings.Contains(why, "解不开") {
		t.Errorf("缺密码时提示应指向密码, got %q", why)
	}

	on.PasswordEnc = "CIPHER"
	if why := set(on); !strings.Contains(why, "解不开") {
		t.Errorf("密文损坏时提示应指向解密失败, got %q", why)
	}

	enc, err := protectSecret("secret")
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	on.PasswordEnc = enc
	if why := set(on); why != "" {
		t.Errorf("凭据齐全时不应报原因, got %q", why)
	}
	if sid, pwd, ok := autoLoginCreds(); !ok || sid != "1120231337" || pwd != "secret" {
		t.Errorf("凭据应该可用, got (%q,%q,%v)", sid, pwd, ok)
	}
}

func TestAutoLoginStateMessages(t *testing.T) {
	seen := map[string]bool{}
	for _, st := range []autoLoginState{autoLoginOff, autoLoginOK, autoLoginNeedUser, autoLoginFailed} {
		if msg := st.message(); msg == "" || seen[msg] {
			t.Errorf("状态 %v 的提示重复或为空: %q", st, msg)
		}
		seen[st.message()] = true
		if st.String() == "" {
			t.Errorf("状态 %v 缺少短名", st)
		}
	}
}

// /api/settings 只读视图:可以告诉前端「有没有存密码」,但不能回显密文。
// 只用 GET 契约验证:POST 会顺带同步计划任务(安装/删除真实任务),
// 不适合在单测里跑。
func TestSettingsViewAPIExposesNoCipher(t *testing.T) {
	srv := httptest.NewServer(newMux(portFirst))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/settings")
	if err != nil {
		t.Fatalf("GET /api/settings 失败:%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/settings 状态码 = %d", resp.StatusCode)
	}
	var got map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("解析设置视图失败:%v", err)
	}
	if _, bad := got["password_enc"]; bad {
		t.Error("设置接口不应回显密码密文")
	}
	if _, bad := got["password"]; bad {
		t.Error("设置接口不应回显密码")
	}
	if _, ok := got["has_password"]; !ok {
		t.Error("设置接口应告知 has_password(前端据此显示「已保存」)")
	}
	for _, k := range []string{"auto_login", "school_sid"} {
		if _, ok := got[k]; !ok {
			t.Errorf("设置接口缺少字段 %s", k)
		}
	}
}

// TestAutoLoginProbeLive 真实打开乐学首页,验证 loginProbeJS 能认出「登录表单」
// 或「已登录」。要联网,默认跳过:
//
//	YH_AUTOLOGIN_LIVE=1 go test -run TestAutoLoginProbeLive -v .
func TestAutoLoginProbeLive(t *testing.T) {
	if os.Getenv("YH_AUTOLOGIN_LIVE") == "" {
		t.Skip("需要联网:设置 YH_AUTOLOGIN_LIVE=1 后运行")
	}
	if !profileMu.TryLock() {
		t.Skip("另一个流程正占用浏览器 profile")
	}
	defer profileMu.Unlock()

	s, err := openBrowser(false)
	if err != nil {
		t.Fatalf("启动浏览器失败:%v", err)
	}
	defer s.close()
	if err := s.navigate(eclassHome, 0); err != nil {
		t.Fatalf("打开乐学首页失败:%v", err)
	}

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := s.eval("(" + loginProbeJS + ")()")
		if err == nil {
			state, errText := classifyLoginProbe(raw)
			t.Logf("页面状态=%s err=%q raw=%s", state, errText, raw)
			switch state {
			case "login", "ready", "captcha":
				return // 三种都说明探测逻辑与真实页面对上了
			}
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatal("30 秒内既没认出登录页,也没认出已登录状态")
}

// TestAutoLoginFillLive 在真实登录页上填一份**故意错误的**凭据,
// 验证「写入输入框 → 提交按钮可用 → 点击」这条链路真的能走通
// (学校会回「用户名或密码错误」,正好验证错误信息的识别)。
//
// 只在登录页改版、需要重新对选择器时手工跑一次:
//
//	YH_AUTOLOGIN_LIVE=1 go test -run TestAutoLoginFillLive -v .
func TestAutoLoginFillLive(t *testing.T) {
	if os.Getenv("YH_AUTOLOGIN_LIVE") == "" {
		t.Skip("需要联网:设置 YH_AUTOLOGIN_LIVE=1 后运行")
	}
	if !profileMu.TryLock() {
		t.Skip("另一个流程正占用浏览器 profile")
	}
	defer profileMu.Unlock()

	s, err := openBrowser(false)
	if err != nil {
		t.Fatalf("启动浏览器失败:%v", err)
	}
	defer s.close()
	if err := s.navigate(eclassHome, 0); err != nil {
		t.Fatalf("打开乐学首页失败:%v", err)
	}

	// 登录页要等 Angular 把表单渲染出来
	if state, _ := waitLoginPageState(s, 20*time.Second); state != "login" {
		t.Skipf("当前不是登录页(状态=%s),跳过填表验证", state)
	}
	out, err := s.eval("(" + loginFillJS("0000000000", "definitely-wrong") + ")()")
	if err != nil {
		t.Fatalf("执行填表 JS 失败:%v", err)
	}
	if ok, why := classifyLoginFill(out); !ok {
		t.Fatalf("填表失败:%s(%s)", why, out)
	}
	t.Logf("填表结果:%s", out)

	// 学校拒绝后应停在登录页并给出提示(具体文案可能变,看到 state=login 即可)
	deadline := time.Now().Add(20 * time.Second)
	var lastState, lastErr string
	for time.Now().Before(deadline) {
		raw, err := s.eval("(" + loginProbeJS + ")()")
		if err == nil {
			lastState, lastErr = classifyLoginProbe(raw)
			if lastState == "login" && lastErr != "" {
				t.Logf("学校返回错误提示:%q", lastErr)
				return
			}
		}
		time.Sleep(time.Second)
	}
	t.Logf("未捕获到错误文案(状态=%s),但填表本身已走通", lastState)
}

// waitLoginPageState 轮询页面状态,直到不是 "away" 或超时。
func waitLoginPageState(s *browserSession, timeout time.Duration) (state, errText string) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if raw, err := s.eval("(" + loginProbeJS + ")()"); err == nil {
			state, errText = classifyLoginProbe(raw)
			if state != "" && state != "away" {
				return state, errText
			}
		}
		time.Sleep(time.Second)
	}
	return state, errText
}

// 自动登录失败后的冷却:避免同一次故障里连着提交两次密码(账号锁定风险)。
func TestAutoLoginCooling(t *testing.T) {
	clearAutoLoginCooling()
	if left := autoLoginCoolingLeft(); left != 0 {
		t.Fatalf("初始不应处于冷却: %v", left)
	}
	setAutoLoginCooling(60 * time.Millisecond)
	if left := autoLoginCoolingLeft(); left <= 0 {
		t.Fatalf("设置冷却后应大于 0: %v", left)
	}
	time.Sleep(90 * time.Millisecond)
	if left := autoLoginCoolingLeft(); left != 0 {
		t.Fatalf("冷却到期后应归零: %v", left)
	}
	clearAutoLoginCooling()
}

// 探测 JS 的域名判断曾经写成 hostname.slice(-12) !== 'bit.edu.cn',
// 而 ".bit.edu.cn" 只有 11 个字符 —— 结果 zy-eclass 永远被判成外域,
// 页面明明已登录却一直返回 away,自动登录永远等不到「登录页」。
// 这里把这类「固定长度截断」钉死,避免再写回去。
func TestLoginProbeHostCheck(t *testing.T) {
	if strings.Contains(loginProbeJS, "slice(-12)") || strings.Contains(loginProbeJS, "slice(-11)") {
		t.Error("探测 JS 不应按固定长度截断域名,请用后缀/正则判断")
	}
	if !strings.Contains(loginProbeJS, ".test(location.hostname)") {
		t.Error("探测 JS 应显式判断 location.hostname 后缀")
	}
	if got := len(".bit.edu.cn"); got != 11 {
		t.Fatalf("后缀长度变了(%d),检查探测逻辑", got)
	}
	// 顺带确认站点常量仍是 https + 主域,防止改成外域
	if !strings.HasPrefix(eclassHome, "https://") || !strings.Contains(eclassHome, ".bit.edu.cn") {
		t.Errorf("eclassHome 异常:%s", eclassHome)
	}
}

// 延河课堂登录表单探测:JS 侧的 vis() 返回的是宽度数字,
// 必须用 !! 转成 JSON 布尔,否则 Go 侧 unmarshal 成 bool 会失败,
// 表单永远判为"没出来"。
func TestAitaFormProbe(t *testing.T) {
	if strings.Contains(aitaFormProbeJS, "form: vis(") || strings.Contains(aitaFormProbeJS, "captcha: vis(") {
		t.Error("探测 JS 的 vis() 要用 !! 包一层,输出必须是布尔值")
	}
	if form, captcha := parseAitaFormProbe(`{"form":true,"captcha":true}`); !form || !captcha {
		t.Error("布尔返回值应解析正确")
	}
	if form, _ := parseAitaFormProbe(`{"form":330,"captcha":230}`); form {
		t.Error("数字返回值不应被当成 true(这正是曾经踩过的坑)")
	}
	if form, _ := parseAitaFormProbe(`{"form":false}`); form {
		t.Error("false 应解析为 false")
	}
	if form, _ := parseAitaFormProbe("not json"); form {
		t.Error("非 JSON 应视为表单未就绪")
	}
	// 填表脚本必须把账号密码当 JSON 字面量嵌进去
	js := aitaLoginFillJS(`11"20`, `pa\ss`)
	if !strings.Contains(js, `"11\"20"`) {
		t.Errorf("账号没有正确转义:\n%s", js[:200])
	}
}
