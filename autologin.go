package main

// 自动登录(可选功能):用保存的学号 + 密码,在 headless 浏览器里替用户
// 走一遍北理工统一身份认证的登录页,省掉「会话失效 → 弹窗等人点」这一步。
//
// 为什么不复刻 CAS 协议(见 BIT101-Android-Login-Tech-Doc 那份文档):
// 乐学的登录早已不是裸 CAS 表单 —— zy-eclass 现在 302 到
// zy-identity.bit.edu.cn(Keycloak brokered CAS),再往上游才到 sso.bit.edu.cn;
// 登录页是锐捷 IAM 的 Angular 应用,POST 前要在页面里做 AES 加密 + 拼
// USTC 风控 payload(#riskSystemSwitch=USTC)。任何一项随学校升级变化,
// 手写协议都会**静默**失败。让页面自己干这些活,我们只负责填两个输入框,
// 只需依赖「登录页上有账号框和密码框」这个最稳定的前提。
//
// 安全边界:
//   · 默认关闭;只有用户在设置页显式开启才保存学号,密码经 DPAPI 加密入库;
//   · 遇到图形验证码 / 短信二次验证 / 页面结构不认识,立刻停下,把窗口交给用户;
//   · 每次运行最多提交一次表单,避免密码错误时把账号刷成锁定。

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type autoLoginState int

const (
	// autoLoginOff 未启用或没有可用凭据,调用方应按「没有自动登录」处理
	autoLoginOff autoLoginState = iota
	// autoLoginOK 会话已建立(业务接口已就绪)
	autoLoginOK
	// autoLoginNeedUser 需要人工:验证码 / 页面不认识 / 迟迟没结果
	autoLoginNeedUser
	// autoLoginFailed 明确失败:账号密码被拒 / 导航失败
	autoLoginFailed
)

func (s autoLoginState) String() string {
	switch s {
	case autoLoginOK:
		return "成功"
	case autoLoginNeedUser:
		return "需要人工完成"
	case autoLoginFailed:
		return "失败"
	}
	return "未启用"
}

// message 给设置页的一句话说清下一步该干什么。
func (s autoLoginState) message() string {
	switch s {
	case autoLoginOK:
		return "自动登录成功,乐学会话已恢复"
	case autoLoginNeedUser:
		return "需要人工完成:学校要求验证码/二次验证,或页面没认出来。请打开「重新登录」补上,其余步骤不用管"
	case autoLoginFailed:
		return "自动登录没成:请检查学号密码(密码改了要重新填),或改用「重新登录」"
	}
	return "未启用自动登录"
}

const (
	// autoLoginBudget 单次自动登录的总时间上限(含导航、填表、等跳转)。
	// 登录页 → Keycloak broker → 乐学是三次跳转,机器慢时实测 6~10 秒。
	autoLoginBudget = 25 * time.Second
	// autoLoginPoll 轮询登录结果的间隔
	autoLoginPoll = 1200 * time.Millisecond
	// autoLoginSettle 提交表单后给页面留的处理时间,再开始判断结果
	autoLoginSettle = 3 * time.Second
)

// loginProbeJS 判断当前页面处于哪个阶段,返回 JSON:
//
//	{state:"ready"}    业务接口已就绪(已登录)
//	{state:"login"}    停在统一身份认证页,可以填表
//	{state:"captcha"}  登录页要求图形验证码 —— 交给人工
//	{state:"away"}     还在跳转 / 落在别的域
//
// 验证码与错误提示都只认**可见**元素:模板里存在一堆隐藏占位 div
// (#captcha-url、#login-error-msg),直接按选择器判断会一直误判。
const loginProbeJS = `async () => {
  const vis = el => {
    if (!el) return false;
    if (el.offsetWidth || el.offsetHeight || el.getClientRects().length) return true;
    const st = getComputedStyle(el);
    return st.visibility !== 'hidden' && st.display !== 'none';
  };
  const text = el => (el ? (el.innerText || el.textContent || '').trim().slice(0, 160) : '');
  const userBox = document.querySelector('#nameInput, input[name="username"], input[autocomplete="username"]');
  const passBox = document.querySelector('input[type="password"], input[autocomplete="new-password"]');
  if (vis(userBox) || vis(passBox)) {
    const cap = [
      'input[placeholder*="验证码"]', 'input[name*="captcha" i]',
      '#captchaInput', '.captcha-input', '.captcha-img', 'img[src*="captcha" i]'
    ].map(sel => document.querySelector(sel)).find(vis);
    const err = ['#login-error-msg', '.login-error', '.ant-form-item-explain-error',
                 '.ant-message-error', '#errorMsg']
      .map(sel => document.querySelector(sel)).find(vis);
    return JSON.stringify({state: cap ? 'captcha' : 'login', err: text(err), url: location.href.slice(0, 200)});
  }
  // 注意别用固定长度截断:".bit.edu.cn" 是 11 个字符,截 12 位会把
  // zy-eclass 判成外域,探测永远返回 away(实测踩过)。
  if (!/(^|\.)bit\.edu\.cn$/.test(location.hostname)) return JSON.stringify({state: 'away'});
  try {
    const r = await fetch('/api/todos?no-intercept=true', {credentials: 'include'});
    const ct = r.headers.get('content-type') || '';
    if (!r.ok || ct.indexOf('json') < 0) return JSON.stringify({state: 'away'});
    const j = await r.json();
    if (Array.isArray(j.todo_list)) return JSON.stringify({state: 'ready'});
  } catch (e) {}
  return JSON.stringify({state: 'away'});
}`

// loginFillJS 把学号密码写进登录页并提交。
//
// Angular(nz-zorro)的输入框监听原生 input 事件,直接赋 .value 它收不到,
// 必须走原型上的 value setter 再派发事件;提交按钮在校验通过前带 disabled,
// 所以按钮点不动时退回到 form.requestSubmit(触发 ngSubmit,而不是绕过
// 页面逻辑的 form.submit)。
func loginFillJS(sid, password string) string {
	sidJSON, _ := json.Marshal(sid)
	pwdJSON, _ := json.Marshal(password)
	return `async () => {
  const SID = ` + string(sidJSON) + `;
  const PWD = ` + string(pwdJSON) + `;
  const vis = el => !!el && (el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const type = (el, v) => {
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    if (desc && desc.set) desc.set.call(el, v); else el.value = v;
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
    el.dispatchEvent(new Event('blur', {bubbles: true}));
  };
  const u = document.querySelector('#nameInput, input[name="username"], input[autocomplete="username"]');
  const p = document.querySelector('input[type="password"], input[autocomplete="new-password"]');
  if (!vis(u) || !vis(p)) return JSON.stringify({ok: false, why: '找不到账号或密码输入框'});
  type(u, SID);
  type(p, PWD);
  await new Promise(r => setTimeout(r, 500));
  const btn = document.querySelector('#submitBtn, button[type="submit"], .login-button');
  if (vis(btn) && !btn.disabled) { btn.click(); return JSON.stringify({ok: true, via: 'button'}); }
  const form = u.closest('form');
  if (form && form.requestSubmit) { form.requestSubmit(); return JSON.stringify({ok: true, via: 'form'}); }
  if (btn) { btn.click(); return JSON.stringify({ok: true, via: 'button-forced'}); }
  return JSON.stringify({ok: false, why: '找不到可用的登录按钮'});
}`
}

// classifyLoginProbe 解析 loginProbeJS 的返回值,便于单测。
// 返回 (状态, 页面上的错误提示);状态不认识时返回 ""。
func classifyLoginProbe(raw string) (string, string) {
	var res struct {
		State string `json:"state"`
		Err   string `json:"err"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &res) != nil {
		return "", ""
	}
	return res.State, strings.TrimSpace(res.Err)
}

// classifyLoginFill 解析 loginFillJS 的返回值。
func classifyLoginFill(raw string) (ok bool, why string) {
	var res struct {
		OK  bool   `json:"ok"`
		Why string `json:"why"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &res) != nil {
		return false, "页面没有返回填表结果"
	}
	return res.OK, strings.TrimSpace(res.Why)
}

// autoLoginCreds 读取可用的自动登录凭据。未启用 / 凭据不全 / 解密失败都返回 false。
func autoLoginCreds() (sid, password string, ok bool) {
	s := currentSettings()
	if !s.AutoLogin {
		return "", "", false
	}
	sid = strings.TrimSpace(s.SchoolSid)
	if sid == "" || s.PasswordEnc == "" {
		return "", "", false
	}
	pwd, err := unprotectSecret(s.PasswordEnc)
	if err != nil || pwd == "" {
		logger.Printf("[登录] 自动登录:读取保存的密码失败(%v)", err)
		return "", "", false
	}
	return sid, pwd, true
}

// autoLoginCredProblem 说明自动登录凭据当前为什么不可用("" = 可用)。
//
// 判据和 autoLoginCreds 同源(都以磁盘上的 settings.json 为准),只是把「不可用」
// 拆成具体原因,免得四种情况都报成同一句话误导人 —— 尤其是 DPAPI 解密失败,
// 加密凭据跟着 exe 换了机器或者换过 Windows 账户时就会踩到,和「没填密码」是两回事。
func autoLoginCredProblem() string {
	s := currentSettings()
	if !s.AutoLogin {
		return autoLoginHintOff
	}
	if strings.TrimSpace(s.SchoolSid) == "" {
		return "还没保存学号,填好后点『保存设置』"
	}
	if s.PasswordEnc == "" {
		return "还没保存密码,填好后点『保存设置』"
	}
	pwd, err := unprotectSecret(s.PasswordEnc)
	if err != nil || pwd == "" {
		logger.Printf("[登录] 自动登录:读取保存的密码失败(%v)", err)
		return "已保存的密码解不开(换过电脑或 Windows 账户就会这样),请重新填写密码并保存"
	}
	return ""
}

// autoLoginHintOff 自动登录开关没开时的统一提示。
const autoLoginHintOff = "自动登录开关没打开:勾上『自动登录』后点『保存设置』再测试"

// autoLoginLastErr 最近一次自动登录失败时页面给的提示(密码错误等),
// 给设置页展示用;成功/切换时清空。
var autoLoginLastErr struct {
	mu   sync.Mutex
	text string
}

func setAutoLoginError(text string) {
	autoLoginLastErr.mu.Lock()
	autoLoginLastErr.text = strings.TrimSpace(text)
	autoLoginLastErr.mu.Unlock()
}

// autoLoginErrorText 最近一次失败原因(空 = 没有具体提示)。
func autoLoginErrorText() string {
	autoLoginLastErr.mu.Lock()
	defer autoLoginLastErr.mu.Unlock()
	return autoLoginLastErr.text
}

// autoLoginCooling 自动登录失败后的冷却:同一次故障里 waitLoginEclass 会紧接着
// 再被调用一次(可见窗口接手那一步),若不拦一下就会在几秒内对同一账号
// 连提两次密码 —— 账号密码错时纯属找锁定。冷却也顺便避免验证码场景白等 25 秒。
var autoLoginCooling struct {
	mu    sync.Mutex
	until time.Time
}

func autoLoginCoolingLeft() time.Duration {
	autoLoginCooling.mu.Lock()
	defer autoLoginCooling.mu.Unlock()
	if time.Now().After(autoLoginCooling.until) {
		return 0
	}
	return autoLoginCooling.until.Sub(time.Now())
}

func setAutoLoginCooling(d time.Duration) {
	autoLoginCooling.mu.Lock()
	autoLoginCooling.until = time.Now().Add(d)
	autoLoginCooling.mu.Unlock()
}

func clearAutoLoginCooling() {
	autoLoginCooling.mu.Lock()
	autoLoginCooling.until = time.Time{}
	autoLoginCooling.mu.Unlock()
}

// autoLoginEclass 在当前浏览器会话里自动完成乐学的统一身份认证。
//
// force=true 用于设置页的「立即测试」(用户显式要求,不受冷却限制)。
func autoLoginEclass(s *browserSession, force bool) autoLoginState {
	if !force {
		if left := autoLoginCoolingLeft(); left > 0 {
			logger.Printf("[登录] 自动登录:上次刚试过,冷却中(还剩 %.0f 秒),跳过", left.Seconds())
			return autoLoginOff
		}
	}
	st := autoLoginRun(s)
	switch st {
	case autoLoginOK:
		clearAutoLoginCooling()
	case autoLoginFailed:
		// 账号密码被拒:长时间冷却,避免用错误密码反复冲撞账号
		setAutoLoginCooling(10 * time.Minute)
	case autoLoginNeedUser:
		// 验证码/页面不认识:短时间内没必要重试,但别耽误用户手工修好后再来
		setAutoLoginCooling(2 * time.Minute)
	}
	return st
}

// autoLoginRun 一次真正的尝试(调用方负责冷却与并发控制)。
//
// 调用方持有 profileMu(同一 profile 只能有一个浏览器),本函数不自己起停浏览器;
// 成功时浏览器已落在乐学域内且 /api/todos 可用,调用方可以直接接着抓取。
func autoLoginRun(s *browserSession) autoLoginState {
	sid, password, ok := autoLoginCreds()
	if !ok {
		return autoLoginOff
	}
	setAutoLoginError("")
	logger.Printf("[登录] 自动登录:用保存的账号完成统一身份认证…")

	if err := s.navigate(eclassHome, 0); err != nil {
		logger.Printf("[登录] 自动登录:打开乐学首页失败(%v)", err)
		return autoLoginFailed
	}

	deadline := time.Now().Add(autoLoginBudget)
	submitted := false
	submittedAt := time.Time{}
	var lastErr string

	for time.Now().Before(deadline) {
		raw, err := s.eval("(" + loginProbeJS + ")()")
		if err != nil {
			// 速度快时导航会换掉执行上下文,这一轮拿不到结果属于正常,继续等
			time.Sleep(autoLoginPoll)
			continue
		}
		state, errText := classifyLoginProbe(raw)
		switch state {
		case "ready":
			logger.Printf("[登录] 自动登录:会话已建立")
			return autoLoginOK

		case "captcha":
			logger.Printf("[登录] 自动登录:登录页要求图形验证码,转人工")
			setAutoLoginError("学校要求图形验证码")
			return autoLoginNeedUser

		case "login":
			// 页面已经把我们填的值拒了(密码错误等),不再重复提交
			if submitted && errText != "" && errText != lastErr {
				logger.Printf("[登录] 自动登录:登录页提示「%s」,转人工", errText)
				setAutoLoginError(errText)
				return autoLoginFailed
			}
			if submitted {
				lastErr = errText
				// 提交后仍在登录页:给足跳转时间,超时交给人工
				time.Sleep(autoLoginPoll)
				continue
			}
			out, ferr := s.eval("(" + loginFillJS(sid, password) + ")()")
			if ferr != nil {
				logger.Printf("[登录] 自动登录:填表失败(%v),转人工", ferr)
				setAutoLoginError("登录页脚本执行失败")
				return autoLoginNeedUser
			}
			if fok, why := classifyLoginFill(out); !fok {
				logger.Printf("[登录] 自动登录:%s,转人工", why)
				setAutoLoginError(why)
				return autoLoginNeedUser
			}
			submitted = true
			submittedAt = time.Now()
			logger.Printf("[登录] 自动登录:已提交登录表单,等待跳转")
			time.Sleep(autoLoginSettle)

		default: // "away":还在 Keycloak / CAS 之间跳转
			if submitted && time.Since(submittedAt) > autoLoginBudget/2 {
				// 提交已经很久还没落到乐学:不再耗时间,让可见窗口接手
				logger.Printf("[登录] 自动登录:提交后迟迟没有回到乐学,转人工")
				setAutoLoginError("提交后没有回到乐学")
				return autoLoginNeedUser
			}
			time.Sleep(autoLoginPoll)
		}
	}

	if submitted {
		logger.Printf("[登录] 自动登录:等待超时,转人工")
		setAutoLoginError("等待登录结果超时")
		return autoLoginNeedUser
	}
	logger.Printf("[登录] 自动登录:没有识别到登录页,转人工")
	setAutoLoginError("页面不是登录页也没有会话")
	return autoLoginNeedUser
}

// ensureEclassSession 打开乐学首页并探测会话。
// probeEclass 只负责 fetch、不负责导航,所以这里把两步绑在一起,避免调用方漏掉导航。
func ensureEclassSession(s *browserSession) bool {
	if err := s.navigate(eclassHome, 0); err != nil {
		return false
	}
	ok, _ := probeEclass(s)
	return ok
}

// autoLoginTestBusy 设置页「立即测试」正在跑时为 true,避免和刷新/巡检抢浏览器。
var autoLoginTestBusy atomic.Bool

// runAutoLoginTest 手动验证一次自动登录(设置页按钮)。
//
// 会话已有效时不白跑一趟:先探一次乐学,已登录就直接报成功。
func runAutoLoginTest() (autoLoginState, error) {
	if !autoLoginTestBusy.CompareAndSwap(false, true) {
		return autoLoginNeedUser, errors.New("已有一次自动登录测试在跑,请稍候")
	}
	defer autoLoginTestBusy.Store(false)

	if why := autoLoginCredProblem(); why != "" {
		return autoLoginOff, errors.New(why)
	}
	if !profileMu.TryLock() {
		return autoLoginNeedUser, errors.New("正在抓取数据或登录中,等它结束再试")
	}
	defer profileMu.Unlock()

	s, err := openBrowser(false)
	if err != nil {
		return autoLoginFailed, err
	}
	defer s.close()

	// 会话还有效就别白填一次表
	if ensureEclassSession(s) {
		recordSource(sourceEclass, true, "")
		setLoginRequired(false)
		return autoLoginOK, nil
	}
	st := autoLoginEclass(s, true)
	if st == autoLoginOK {
		recordSource(sourceEclass, true, "")
		setLoginRequired(false)
	} else {
		recordSource(sourceEclass, false, "自动登录未完成:"+st.String())
	}
	return st, nil
}

// ---------------------------------------------------------------------------
// 延河课堂(aita.yanhekt.cn)登录
//
// 和乐学不同,延河课堂没有统一身份认证入口:它自己的 yjlogin 页面要求
// 「用户名/学号 + 密码 + 图形验证码」三件套。图形码没法自动识别,所以这里的
// 目标是「把能自动的都自动掉」——账号密码填好、焦点落在验证码框,用户只剩敲
// 四个字符;万一页面没要求验证码,就直接点登录走完整自动。
// ---------------------------------------------------------------------------

// aitaFormProbeJS 判断延河课堂登录表单是否已经渲染出来。
// yjlogin 是前端渲染的页面,导航回来时可能只有一个空壳,必须等到输入框出现
// 再填,否则会误判成「没找到登录框」。
const aitaFormProbeJS = `(() => {
  const vis = el => !!el && (el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const acc = document.querySelector('input[name="account"], input[placeholder*="学号"], input[placeholder*="用户名"]');
  const pwd = document.querySelector('input[name="password"], input[type="password"]');
  const code = document.querySelector('input[name="code"], input[placeholder*="验证码"]');
  // 注意 !!vis(...):vis 返回的是 offsetWidth 之类的数字,直接塞进 JSON
  // 会让 Go 侧按 bool 解析失败(实测踩过)。
  return JSON.stringify({form: !!vis(acc) && !!vis(pwd), captcha: !!vis(code)});
})()`

// aitaLoginFillJS 把学号密码写进延河课堂登录表单,并把焦点放到验证码框。
// 页面没有验证码框时直接点「登录」(少数情况下平台不要求)。
func aitaLoginFillJS(account, password string) string {
	accJSON, _ := json.Marshal(account)
	pwdJSON, _ := json.Marshal(password)
	return `async () => {
  const ACC = ` + string(accJSON) + `;
  const PWD = ` + string(pwdJSON) + `;
  const vis = el => !!el && (el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const type = (el, v) => {
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    if (desc && desc.set) desc.set.call(el, v); else el.value = v;
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
    el.dispatchEvent(new Event('blur', {bubbles: true}));
  };
  const acc = document.querySelector('input[name="account"], input[placeholder*="学号"], input[placeholder*="用户名"]');
  const pwd = document.querySelector('input[name="password"], input[type="password"]');
  if (!vis(acc) || !vis(pwd)) return JSON.stringify({ok: false, why: '没找到延河课堂的账号/密码框'});
  if (acc.value !== ACC) type(acc, ACC);
  if (pwd.value !== PWD) type(pwd, PWD);
  await new Promise(r => setTimeout(r, 350));
  const code = document.querySelector('input[name="code"], input[placeholder*="验证码"]');
  if (vis(code)) { code.focus(); return JSON.stringify({ok: true, prefill: true}); }
  const btn = [...document.querySelectorAll('button')].find(b =>
    vis(b) && /^登录$/.test((b.innerText || '').replace(/\s+/g, '')));
  if (btn) { btn.click(); return JSON.stringify({ok: true, submitted: true}); }
  return JSON.stringify({ok: true, prefill: true});
}`
}

// aitaLoggedIn 在当前页面(必须是 aita 域)判断会话是否可用,不做导航。
func aitaLoggedIn(s *browserSession) bool {
	out, err := s.eval("(" + jsCheckLogin + ")()")
	if err != nil {
		return false
	}
	var res struct {
		OK bool `json:"ok"`
	}
	return json.Unmarshal([]byte(out), &res) == nil && res.OK
}

// autoLoginAita 把延河课堂登录做到「人工只剩验证码」的程度。
//
//	ok        会话已就绪(本来就在线,或页面没要验证码、已经自动登录成功)
//	prefilled 账号密码已填好,只差图形验证码
//	why       给人看的一句话(为空表示没启用自动登录,保持原有流程)
func autoLoginAita(s *browserSession) (ok, prefilled bool, why string) {
	sid, password, have := autoLoginCreds()
	if !have {
		return false, false, ""
	}
	if err := s.navigate(portalURL, 0); err != nil {
		return false, false, "打不开延河课堂"
	}
	if aitaLoggedIn(s) {
		return true, false, "延河课堂会话仍有效"
	}
	// 等前端把登录表单渲染出来(实测冷启动 5~10 秒)
	if !waitAitaLoginForm(s, 20*time.Second) {
		return false, false, "延河课堂登录页没有出现账号密码框"
	}
	out, err := s.eval("(" + aitaLoginFillJS(sid, password) + ")()")
	if err != nil {
		return false, false, "延河课堂登录页脚本执行失败"
	}
	var res struct {
		OK        bool   `json:"ok"`
		Prefill   bool   `json:"prefill"`
		Submitted bool   `json:"submitted"`
		Why       string `json:"why"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &res) != nil || !res.OK {
		if res.Why == "" {
			res.Why = "没认出延河课堂的登录表单"
		}
		return false, false, res.Why
	}
	if !res.Submitted {
		logger.Printf("[登录] 延河课堂:账号密码已填好,只差图形验证码")
		return false, true, "账号密码已填好,只需输入图形验证码"
	}
	// 没有验证码,点了登录:等会话生效(最多 15 秒)
	for i := 0; i < 10; i++ {
		time.Sleep(autoLoginPoll)
		if aitaLoggedIn(s) {
			logger.Printf("[登录] 延河课堂:已自动登录")
			return true, false, "延河课堂已自动登录"
		}
	}
	return false, false, "延河课堂登录没有成功(账号密码是否正确?)"
}

// parseAitaFormProbe 解析 aitaFormProbeJS 的返回值。
// 字段必须是 JSON 布尔值:vis() 返回的是宽度数字,JS 侧没用 !! 包一层时
// 这里会解析失败、表单一直判为"没出来"(实测踩过)。
func parseAitaFormProbe(raw string) (form, captcha bool) {
	var res struct {
		Form    bool `json:"form"`
		Captcha bool `json:"captcha"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &res) != nil {
		return false, false
	}
	return res.Form, res.Captcha
}

// waitAitaLoginForm 轮询等待延河课堂登录表单渲染完成。
func waitAitaLoginForm(s *browserSession, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if out, err := s.eval(aitaFormProbeJS); err == nil {
			if form, _ := parseAitaFormProbe(out); form {
				return true
			}
		}
		time.Sleep(time.Second)
	}
	return false
}
