package main

import (
	"net/http"
	"net/url"
	"path/filepath"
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

// /api/todos 的解析:课程名课号由待办自带,course_id 为 0 的条目要丢掉。
func TestParseTodos(t *testing.T) {
	raw := []byte(`{"todo_list":[
	  {"course_id":22532,"course_name":"机械工程基础I","type":"homework","id":9865,
	   "title":"作业B-8","end_time":"2027-01-03T15:59:00Z"},
	  {"course_id":22532,"course_name":"机械工程基础I","type":"exam","id":1074,
	   "title":"测试三","end_time":"2026-12-20T15:59:00Z"},
	  {"course_id":0,"course_name":"","type":"homework","id":1,"title":"无课程","end_time":""}
	]}`)
	items, courses, err := parseTodos(raw)
	if err != nil {
		t.Fatalf("解析失败:%v", err)
	}
	if len(items) != 2 {
		t.Fatalf("course_id=0 的条目应被丢弃,实际 %d 条", len(items))
	}
	if items[0].Zy != "22532" || items[0].Kind != "homework" || items[0].SC != -1 {
		t.Fatalf("待办条目归一不符:%+v", items[0])
	}
	if len(courses) != 1 || courses[0].Title != "机械工程基础I" {
		t.Fatalf("同一门课只应产生一条课程记录:%+v", courses)
	}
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
func TestMergeCourseTitles(t *testing.T) {
	got := []Course{{ZyID: "22532", Title: "来自待办"}}
	mergeCourseTitles(&got, []Course{
		{ZyID: "22532", Title: "来自 my-courses"},
		{ZyID: "22757", Title: "只有课表里有"},
		{ZyID: "", Title: "空号"},
	})
	if len(got) != 2 {
		t.Fatalf("应合并成 2 门课,实际 %+v", got)
	}
	if got[0].Title != "来自待办" {
		t.Fatalf("已有标题不应被覆盖:%+v", got[0])
	}
	if got[1].ZyID != "22757" {
		t.Fatalf("缺的课程应补上:%+v", got[1])
	}
}

// 会话失效与网络错误要分开:只有前者该丢掉保存的 cookie。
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
