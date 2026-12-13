package main

// 会话凭据:按域名保存的 cookie 罐(乐学 + 它背后的北理工统一身份认证 + 智慧树)。
//
// 为什么值得单独做一层:
//   - 两个平台的接口都是纯 HTTP JSON,凭据只有一个会话 cookie;
//   - 有了 cookie 就能完全不起浏览器(见 docs/zy-cdc-api.md 第 5 节);
//   - 把 CAS/Keycloak 那几层的 cookie 也一并存下来,乐学的会话过期后
//     **纯 HTTP 就能沿着重定向链静默续期**,不必再开浏览器登录;
//   - 智慧树同理:登录态就是 .zhihuishu.com 的 CAS cookie,带上它打一个
//     getLoginUserInfo 就能判登录(实测 50-200ms),不必为此开页面。
//
// 存的是 JSON(DPAPI 加密后进 settings.json 的 session_cookies_enc),
// 每条都保留域名/路径/过期时间:不同域的同名 cookie 不会互相污染,
// 因此两个平台共用一个罐也互不干扰。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/chromedp"
)

// cookieScope 我们关心的域:乐学、它背后的北理工统一身份认证(CAS 与 Keycloak
// 都在这个后缀下),以及智慧树。域名一旦换了这里要跟着改,否则会话过期后的
// 纯 HTTP 静默续期会退化成要人工登录。
var cookieScope = []string{"bit.edu.cn", "zhihuishu.com"}

// storedCookie 落盘的 cookie。Expires=0 表示会话 cookie
// (浏览器关掉就丢,我们存下来照样能在新进程里继续用)。
type storedCookie struct {
	Name     string `json:"n"`
	Value    string `json:"v"`
	Domain   string `json:"d"`
	Path     string `json:"p,omitempty"`
	Expires  int64  `json:"e,omitempty"`
	Secure   bool   `json:"s,omitempty"`
	HTTPOnly bool   `json:"h,omitempty"`
}

// sessionJar 我们的 http.CookieJar:按域名/路径匹配,过期的自然被忽略。
type sessionJar struct {
	mu      sync.Mutex
	cookies []storedCookie
}

func newSessionJar(list []storedCookie) *sessionJar {
	return &sessionJar{cookies: append([]storedCookie(nil), list...)}
}

// domainMatch 判断 host 是否落在 cookie 的域里:.bit.edu.cn 匹配子域,
// 不带点的是 host-only。
func domainMatch(host, domain string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	host = strings.ToLower(host)
	if domain == "" {
		return false
	}
	if strings.HasPrefix(domain, ".") {
		base := domain[1:]
		return host == base || strings.HasSuffix(host, domain)
	}
	return host == domain
}

func pathMatch(reqPath, cookiePath string) bool {
	if cookiePath == "" {
		cookiePath = "/"
	}
	return strings.HasPrefix(reqPath, cookiePath)
}

// Cookies 实现 http.CookieJar。
func (j *sessionJar) Cookies(u *url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	var out []*http.Cookie
	for _, c := range j.cookies {
		if !domainMatch(u.Hostname(), c.Domain) || !pathMatch(u.Path, c.Path) {
			continue
		}
		if c.Expires > 0 && now.Unix() > c.Expires {
			continue // 过期了,别再发出去
		}
		if c.Secure && u.Scheme != "https" {
			continue
		}
		out = append(out, &http.Cookie{Name: c.Name, Value: c.Value, Path: c.Path})
	}
	return out
}

// SetCookies 实现 http.CookieJar:服务端续期时发回来的新 cookie 要收下。
func (j *sessionJar) SetCookies(u *url.URL, cs []*http.Cookie) {
	if len(cs) == 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range cs {
		domain := c.Domain
		if domain == "" {
			domain = u.Hostname()
		}
		if !inCookieScope(domain) {
			continue
		}
		exp := int64(0)
		if !c.Expires.IsZero() {
			exp = c.Expires.Unix()
		} else if c.MaxAge < 0 {
			// 服务端让删掉(Expires=1970 / Max-Age=0)
			j.dropLocked(c.Name, domain, c.Path)
			continue
		}
		item := storedCookie{Name: c.Name, Value: c.Value, Domain: domain,
			Path: c.Path, Expires: exp, Secure: c.Secure, HTTPOnly: c.HttpOnly}
		j.putLocked(item)
	}
}

// putLocked 同 (Name, Domain, Path) 覆盖,否则追加。
func (j *sessionJar) putLocked(c storedCookie) {
	if c.Path == "" {
		c.Path = "/"
	}
	for i := range j.cookies {
		o := &j.cookies[i]
		if o.Name == c.Name && strings.EqualFold(o.Domain, c.Domain) && o.Path == c.Path {
			*o = c
			return
		}
	}
	j.cookies = append(j.cookies, c)
}

func (j *sessionJar) dropLocked(name, domain, path string) {
	if path == "" {
		path = "/"
	}
	kept := j.cookies[:0]
	for _, c := range j.cookies {
		if c.Name == name && strings.EqualFold(c.Domain, domain) && c.Path == path {
			continue
		}
		kept = append(kept, c)
	}
	j.cookies = kept
}

// snapshot 导出当前罐内容(落盘用)。
func (j *sessionJar) snapshot() []storedCookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]storedCookie, len(j.cookies))
	copy(out, j.cookies)
	return out
}

// header 拼成 Cookie 头(日志/兜底用,正常走 http.Client 的 Jar)。
func (j *sessionJar) header(u *url.URL) string {
	var parts []string
	for _, c := range j.Cookies(u) {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

func inCookieScope(domain string) bool {
	d := strings.ToLower(strings.TrimPrefix(domain, "."))
	for _, s := range cookieScope {
		if d == s || strings.HasSuffix(d, "."+s) {
			return true
		}
	}
	return false
}

// hasScope 罐里是否存过某个域后缀下的凭据(只看有没有,不看是否过期 ——
// 判断「该不该试纯 HTTP」用;过期与否由服务端的应答说了算)。
// 两个平台共用一个罐,所以乐学那边不能再用「罐非空」当判据。
func (j *sessionJar) hasScope(suffix string) bool {
	suffix = strings.ToLower(strings.TrimPrefix(suffix, "."))
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range j.cookies {
		d := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		if d == suffix || strings.HasSuffix(d, "."+suffix) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- 落盘

var sessionJarState struct {
	mu     sync.Mutex
	jar    *sessionJar
	loaded bool
	saved  string // 上次落盘的明文 JSON:DPAPI 每次加密结果都不同,只能比明文
}

// sessionCookies 读取保存的 cookie 罐(空罐 = 没存过)。
func sessionCookies() *sessionJar {
	sessionJarState.mu.Lock()
	defer sessionJarState.mu.Unlock()
	if sessionJarState.loaded {
		return sessionJarState.jar
	}
	sessionJarState.loaded = true
	sessionJarState.jar = newSessionJar(nil)
	enc := strings.TrimSpace(currentSettings().SessionCookiesEnc)
	if enc == "" {
		return sessionJarState.jar
	}
	plain, err := unprotectSecret(enc)
	if err != nil {
		logger.Printf("[会话] 保存的 cookie 解不开(%v),当作没存过", err)
		return sessionJarState.jar
	}
	var list []storedCookie
	if json.Unmarshal([]byte(plain), &list) != nil {
		return sessionJarState.jar
	}
	sessionJarState.jar = newSessionJar(list)
	sessionJarState.saved = plain
	return sessionJarState.jar
}

// saveSessionCookies 把罐内容加密写进设置。
// 内容没变就什么都不做 —— 服务端几乎每个响应都带 Set-Cookie(role_token 等),
// 不比较的话每次刷新都会写几十次盘、刷几十行日志。
func saveSessionCookies() {
	jar := sessionCookies()
	before := len(jar.snapshot())
	snapshot := jar.snapshot()
	plain, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	sessionJarState.mu.Lock()
	changed := sessionJarState.saved != string(plain)
	if changed {
		sessionJarState.saved = string(plain)
	}
	sessionJarState.mu.Unlock()
	if !changed {
		return
	}
	enc, err := protectSecret(string(plain))
	if err != nil {
		logger.Printf("[会话] cookie 加密失败,本次不保存:%v", err)
		return
	}
	s := currentSettings()
	if s.SessionCookiesEnc == enc {
		return
	}
	s.SessionCookiesEnc = enc
	replaceSettingsCache(s)
	if err := writeSettings(s); err != nil {
		logger.Printf("[会话] cookie 保存失败:%v", err)
		return
	}
	// 只在条数变化时吭声(常见的变化是 role_token 轮换,不必每次都说)
	if len(snapshot) != before {
		logger.Printf("[会话] 已保存 %d 个 cookie(%s)", len(snapshot), strings.Join(cookieScope, " / "))
	}
}

// clearSessionCookies 全部作废(两个平台都判定失效时用)。
func clearSessionCookies() {
	sessionJarState.mu.Lock()
	sessionJarState.jar = newSessionJar(nil)
	sessionJarState.loaded = true
	sessionJarState.mu.Unlock()
	s := currentSettings()
	if s.SessionCookiesEnc == "" {
		return
	}
	s.SessionCookiesEnc = ""
	replaceSettingsCache(s)
	if err := writeSettings(s); err != nil {
		logger.Printf("[会话] 清理 cookie 失败:%v", err)
	}
}

// ---------------------------------------------------------------- 从浏览器取

// captureCookiesFromBrowser 把浏览器里的会话 cookie 收进罐里,并落盘。
// 浏览器登录成功后调用一次,之后纯 HTTP 采集与静默续期都用这份凭据。
//
// 用 Storage.getCookies(整个浏览器上下文)而不是 Network.getCookies:
// 后者在新版 Edge 上不带 urls 时只返回「当前页面能看到的」cookie(实测当前页是
// about:blank 时返回 0 个),sso/keycloak/智慧树那几层会丢;
// 而正是那几层才能让会话过期后纯 HTTP 静默续期(见 docs/zy-cdc-api.md 第 5 节)。
func captureCookiesFromBrowser(s *browserSession) error {
	nctx, cancel := context.WithTimeout(s.tab, actionTO)
	defer cancel()
	res, err := chromedp.Call(nctx, storage.GetCookies, storage.GetCookiesParams{})
	if err != nil {
		return fmt.Errorf("读取浏览器 Cookie 失败:%w", err)
	}
	jar := sessionCookies()
	jar.mu.Lock()
	for _, c := range res.Cookies {
		if !inCookieScope(c.Domain) {
			continue
		}
		exp := int64(c.Expires)
		if c.Session || exp <= 0 {
			// 浏览器里的会话 cookie 没有过期时间,但我们存下来是长期用的:
			// 给个保守上限,超过这个时间还没被服务端续过就当它无效。
			exp = time.Now().Add(7 * 24 * time.Hour).Unix()
		}
		jar.putLocked(storedCookie{
			Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path,
			Expires: exp,
			Secure:  c.Secure, HTTPOnly: c.HTTPOnly,
		})
	}
	jar.mu.Unlock()
	saveSessionCookies()
	return nil
}

// seedBrowserCookies 把会话罐里某个域下的 cookie 灌进浏览器。
//
// 为什么需要:浏览器里的会话 cookie(智慧树的 CASTGC/CASLOGC 就是)关窗即丢,
// 而罐里那份还在有效期内。不灌回去的话,每轮刷新都等于「没登录」:
// 登录探测说已登录(纯 HTTP 用罐),抓取却是 401(页面用浏览器),
// 用户会被莫名其妙地反复要求登录。
//
// 只写不删:罐里过期的条目跳过。调用方应先 capture 再 seed,
// 浏览器自己更新过的值才不会被罐里的旧值盖住。
func seedBrowserCookies(s *browserSession, suffix string) error {
	suffix = strings.ToLower(strings.TrimPrefix(suffix, "."))
	nj := sessionCookies()
	nj.mu.Lock()
	params := make([]*network.CookieParam, 0, 64)
	now := time.Now().Unix()
	for _, c := range nj.cookies {
		d := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		if d != suffix && !strings.HasSuffix(d, "."+suffix) {
			continue
		}
		if c.Expires > 0 && now >= c.Expires {
			continue
		}
		path := c.Path
		if path == "" {
			path = "/"
		}
		p := &network.CookieParam{
			Name: c.Name, Value: c.Value, Domain: c.Domain, Path: path,
			Secure: c.Secure, HTTPOnly: c.HTTPOnly,
		}
		if c.Expires > 0 {
			p.Expires = cdp.TimeSinceEpoch(c.Expires)
		}
		params = append(params, p)
	}
	nj.mu.Unlock()
	if len(params) == 0 {
		return nil
	}
	nctx, cancel := context.WithTimeout(s.tab, actionTO)
	defer cancel()
	_, err := chromedp.Run(nctx, func(ctx context.Context, t *chromedp.Target) (chromedp.Void, error) {
		_, e := cdp.Call(ctx, t, network.SetCookies, network.SetCookiesParams{Cookies: params})
		return chromedp.Void{}, e
	})
	if err != nil {
		return fmt.Errorf("写入浏览器 Cookie 失败:%w", err)
	}
	logger.Printf("[会话] 已把 %d 个 %s cookie 灌回浏览器", len(params), suffix)
	return nil
}

// newSessionClient 造一个带 cookie 罐的 HTTP 客户端。
// 默认跟随重定向(最多 12 跳):乐学的会话续期是一条
// /api → Keycloak → sso.bit.edu.cn → 带 ticket 回来的纯重定向链,
// 只有跟着走完才能拿到新 session。每跳都经过 Jar,新 cookie 自动收下。
func newSessionClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		Jar:     sessionCookies(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 12 {
				return fmt.Errorf("重定向过多(%d 跳),放弃", len(via))
			}
			return nil
		},
	}
}
