package main

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// withTempSettings 把设置文件指到临时目录,避免测试动到真实的 settings.json。
func withTempSettings(t *testing.T) {
	t.Helper()
	oldPath := settingsJSON
	oldJar := sessionJarState.jar
	oldLoaded := sessionJarState.loaded
	settingsJSON = filepath.Join(t.TempDir(), "settings.json")
	sessionJarState.jar, sessionJarState.loaded = nil, false
	// currentSettings 有 sync.Once 缓存,测试里要让它重新读临时文件
	settingsOnce = sync.Once{}
	if err := writeSettings(defaultSettings()); err != nil {
		t.Fatalf("准备临时设置失败:%v", err)
	}
	t.Cleanup(func() {
		settingsJSON = oldPath
		sessionJarState.jar, sessionJarState.loaded = oldJar, oldLoaded
		settingsOnce = sync.Once{}
		currentSettings() // 重新读回真实设置,别让后面的测试拿到临时值
	})
}

// 会话 cookie 罐:DPAPI 加密落盘、按域名分发、新 cookie 自动覆盖、过期不再发。
func TestSessionCookieRoundTrip(t *testing.T) {
	withTempSettings(t)

	jar := sessionCookies()
	jar.SetCookies(mustURL(t, "https://zy-cdc.bit.edu.cn/api/user"), []*http.Cookie{
		{Name: "session", Value: "V2-abc", Path: "/"},
	})
	jar.SetCookies(mustURL(t, "https://sso.bit.edu.cn/cas/login"), []*http.Cookie{
		{Name: "SESSION", Value: "sso-1", Path: "/cas/"},
	})
	saveSessionCookies()

	if enc := currentSettings().SessionCookiesEnc; enc == "" || strings.Contains(enc, "V2-abc") {
		t.Fatalf("落盘的应是密文,实际 %q", enc)
	}

	// 换个进程视角:清掉内存罐,从磁盘读回来
	sessionJarState.jar, sessionJarState.loaded = nil, false
	got := sessionCookies()
	if h := got.header(mustURL(t, "https://zy-cdc.bit.edu.cn/api/todos")); h != "session=V2-abc" {
		t.Fatalf("乐学请求只该带自己的 cookie,实际 %q", h)
	}
	if h := got.header(mustURL(t, "https://sso.bit.edu.cn/cas/serviceValidate")); h != "SESSION=sso-1" {
		t.Fatalf("统一身份认证请求该带自己的 cookie,实际 %q", h)
	}
	// 域不匹配就不该带出去
	if h := got.header(mustURL(t, "https://zy-eclass.bit.edu.cn/api/todos")); h != "" {
		t.Fatalf("host-only cookie 不该发给别的域名,实际 %q", h)
	}

	// 服务端续期回来的同名 cookie 要覆盖旧的
	got.SetCookies(mustURL(t, "https://zy-cdc.bit.edu.cn/api/user"), []*http.Cookie{
		{Name: "session", Value: "V2-new", Path: "/"},
	})
	if h := got.header(mustURL(t, "https://zy-cdc.bit.edu.cn/api/todos")); h != "session=V2-new" {
		t.Fatalf("应覆盖成新值,实际 %q", h)
	}

	clearSessionCookies()
	sessionJarState.jar, sessionJarState.loaded = nil, false
	if len(sessionCookies().snapshot()) != 0 {
		t.Fatal("清空后应读不到任何 cookie")
	}
}

// 服务端删 cookie(Max-Age<0)要真的删掉。
func TestSessionJarDropCookie(t *testing.T) {
	jar := newSessionJar(nil)
	u := mustURL(t, "https://zy-cdc.bit.edu.cn/")
	jar.SetCookies(u, []*http.Cookie{{Name: "role_token", Value: "x", Path: "/"}})
	if len(jar.snapshot()) != 1 {
		t.Fatalf("应写入 1 个 cookie,实际 %d", len(jar.snapshot()))
	}
	jar.SetCookies(u, []*http.Cookie{{Name: "role_token", Value: "", Path: "/", MaxAge: -1}})
	if len(jar.snapshot()) != 0 {
		t.Fatalf("应删掉该 cookie,实际 %d", len(jar.snapshot()))
	}
}

// 过期的 cookie 不再发给服务端。
func TestSessionJarExpired(t *testing.T) {
	jar := newSessionJar([]storedCookie{{
		Name: "session", Value: "old", Domain: "zy-cdc.bit.edu.cn", Path: "/",
		Expires: time.Now().Add(-time.Hour).Unix(),
	}})
	if h := jar.header(mustURL(t, "https://zy-cdc.bit.edu.cn/api/todos")); h != "" {
		t.Fatalf("过期 cookie 不该再发,实际 %q", h)
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatalf("解析 URL 失败:%v", err)
	}
	return u
}

// 列表条目 -> Item:作业带 user_submit_count 与 data.description;
// 问卷没有 per-user 提交标志,保持 -1;考试描述取顶层 description;无截止时间的丢弃。
func TestItemFromActivity(t *testing.T) {
	hw := map[string]any{
		"id": 9865.0, "title": "作业B-8", "end_time": "2027-01-03T15:59:00Z",
		"user_submit_count": 1.0,
		"data":              map[string]any{"description": "<p>要求</p>"},
	}
	it, ok := itemFromActivity("22532", "homework_activities", hw)
	if !ok || it.Kind != kindHomework || it.SC != 1 || it.Desc != "<p>要求</p>" {
		t.Fatalf("作业映射不符:%+v ok=%v", it, ok)
	}

	qn := map[string]any{"id": 4599.0, "title": "课前调研", "end_time": "2026-12-10T02:00:00Z",
		"data": map[string]any{"description": "请回答"}}
	it, ok = itemFromActivity("21875", "questionnaires", qn)
	if !ok || it.Kind != kindQuestionnaire || it.SC != -1 {
		t.Fatalf("问卷应保持「提交数未知」:%+v ok=%v", it, ok)
	}

	ex := map[string]any{"id": 1075.0, "title": "测试四", "end_time": "2026-12-20T15:59:00Z",
		"description": "<p>截止</p>"}
	it, ok = itemFromActivity("21875", "exams", ex)
	if !ok || it.Kind != kindExam || it.Desc != "<p>截止</p>" || it.SC != -1 {
		t.Fatalf("考试映射不符:%+v ok=%v", it, ok)
	}

	if _, ok := itemFromActivity("22532", "homework_activities", map[string]any{"id": 1.0}); ok {
		t.Fatal("没有截止时间的活动不应进清单")
	}
}

// 深扫不再依赖延河课堂的课程表:待办里的课程与 my-courses 的课程要合并去重。
func TestEclassNotLoggedInDetection(t *testing.T) {
	cases := []struct {
		name   string
		status int
		ctype  string
		want   bool
	}{
		{"302 到统一身份认证", 302, "text/html", true},
		{"401", 401, "application/json", true},
		{"返回登录页 HTML", 200, "text/html; charset=utf-8", true},
		{"正常 JSON", 200, "application/json; charset=utf-8", false},
	}
	for _, c := range cases {
		got := isEclassAuthFailure(c.status, c.ctype)
		if got != c.want {
			t.Errorf("%s: isEclassAuthFailure(%d,%q) = %v, want %v",
				c.name, c.status, c.ctype, got, c.want)
		}
	}
}

// 两个平台共用一个 cookie 罐:乐学那边「要不要试纯 HTTP」必须按自己的域判,
// 不能看罐里有没有东西(否则只登了智慧树时,乐学会白试一轮纯 HTTP)。
func TestSessionJarHasScope(t *testing.T) {
	jar := newSessionJar(nil)
	if jar.hasScope("zhihuishu.com") || jar.hasScope("bit.edu.cn") {
		t.Fatal("空罐不该命中任何域")
	}
	jar.putLocked(storedCookie{Name: "session", Value: "v", Domain: ".bit.edu.cn", Path: "/"})
	if !jar.hasScope("bit.edu.cn") {
		t.Fatal("应命中 bit.edu.cn")
	}
	if jar.hasScope("zhihuishu.com") {
		t.Fatal("不该命中 zhihuishu.com")
	}
	jar.putLocked(storedCookie{Name: "CASTGC", Value: "v", Domain: "onlineservice-api.zhihuishu.com", Path: "/"})
	if !jar.hasScope("zhihuishu.com") {
		t.Fatal("host-only 的智慧树 cookie 也应命中 zhihuishu.com")
	}
}

// 会话罐与浏览器的对齐判据:谁更新由 jt-cas 的 iat 决定。
// 线上踩过的坑——登录后浏览器被 kill,Chromium 没把新 cookie 落盘,下一个浏览器
// 恢复出旧会话;如果无条件「浏览器覆盖罐」,刚拿到的有效会话就被盖成死的。
func TestCookieIssuedAt(t *testing.T) {
	mk := func(iat int64) string {
		payload := base64.RawURLEncoding.EncodeToString([]byte(`{"iat":` + strconv.FormatInt(iat, 10) + `,"exp":1}`))
		return "eyJhbGciOiJFUzI1NiJ9." + payload + ".sig"
	}
	if got := cookieIssuedAt([]storedCookie{{Name: "jt-cas", Value: mk(1797158844)}}); got != 1797158844 {
		t.Fatalf("iat 解析错:%d", got)
	}
	if got := cookieIssuedAt([]storedCookie{{Name: "CASTGC", Value: "TGT-1"}}); got != 0 {
		t.Fatalf("没有 jt-cas 时应返回 0,得到 %d", got)
	}
	if got := cookieIssuedAt([]storedCookie{{Name: "jt-cas", Value: "bad.token"}}); got != 0 {
		t.Fatalf("解析失败时应返回 0,得到 %d", got)
	}
}

// 真起浏览器:罐里是新会话、浏览器里是旧会话(复现「被 kill 的浏览器留下的副本」),
// syncBrowserCookies 结束后两边都必须是最新的那份。
func TestSyncBrowserCookiesKeepsNewer(t *testing.T) {
	if testing.Short() {
		t.Skip("联网冒烟测试,-short 跳过")
	}
	withTempSettings(t)
	oldProfile := profileDir
	dir, err := os.MkdirTemp("", "sync-cookie-*")
	if err != nil {
		t.Fatal(err)
	}
	profileDir = filepath.Join(dir, "profile")
	os.MkdirAll(profileDir, 0o755)
	defer func() {
		profileDir = oldProfile
		os.RemoveAll(dir)
	}()

	s, err := openBrowser(false)
	if err != nil {
		t.Fatalf("启动浏览器失败:%v", err)
	}
	defer s.close()

	mk := func(iat int64) string {
		payload := base64.RawURLEncoding.EncodeToString([]byte(`{"iat":` + strconv.FormatInt(iat, 10) + `}`))
		return "eyJhbGciOiJFUzI1NiJ9." + payload + ".sig"
	}
	const newer, older = int64(1797158844), int64(1797000000)

	jar := sessionCookies()
	jar.putLocked(storedCookie{Name: "jt-cas", Value: mk(newer), Domain: ".zhihuishu.com", Path: "/"})
	setBrowserCookie(t, s, "jt-cas", mk(older), ".zhihuishu.com")

	syncBrowserCookies(s, "zhihuishu.com")

	if got := cookieIssuedAt(jarCookies("zhihuishu.com")); got != newer {
		t.Fatalf("罐里的新会话被浏览器的旧副本盖掉了:iat=%d", got)
	}
	bc, err := browserCookies(s, "zhihuishu.com")
	if err != nil {
		t.Fatal(err)
	}
	if got := cookieIssuedAt(bc); got != newer {
		t.Fatalf("浏览器应被灌回罐里的新会话,实际 iat=%d", got)
	}
}
