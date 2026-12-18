package main

import "testing"

// 外站链接必须被识别出来交给系统浏览器,应用自己的页面必须留在窗口里。
// (应用页面走 mygo 协议;Windows 上 WebView2 把自定义协议呈现为
//
//	http://mygo.localhost,两种写法都要认。)
func TestIsExternalURL(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"mygo://localhost/", false},
		{"mygo://localhost/settings", false},
		{"http://mygo.localhost/", false},
		{"http://mygo.localhost/settings?tab=1", false},
		{"HTTP://MYGO.LOCALHOST/", false},
		{"https://zy-eclass.bit.edu.cn/user/index", true},
		{"https://aita.yanhekt.cn/education/", true},
		{"http://127.0.0.1:8765/", true}, // 万一还有旧文档里的地址,也别让窗口跳走
		{"about:blank", false},
		{"javascript:void(0)", false},
		{"", false},
	}
	for _, c := range cases {
		if got := isExternalURL(c.url); got != c.want {
			t.Errorf("isExternalURL(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}

// hasArg 用于把 --quit 从单实例转交过来的命令行里挑出来。
func TestHasArg(t *testing.T) {
	if !hasArg([]string{"--days", "3", "--quit"}, "--quit") {
		t.Fatal("应当识别 --quit")
	}
	if hasArg([]string{"--fetch", "--notify"}, "--quit") {
		t.Fatal("不应误判")
	}
	if hasArg(nil, "--quit") {
		t.Fatal("空参数不应命中")
	}
}

// 角色必须由「窗口当前显示哪一页」决定:设置页 /settings、速查页 /,
// 登录向导(/login)是速查窗口里的临时状态,不参与去重。
func TestRoleOfURL(t *testing.T) {
	cases := []struct {
		url  string
		want winRole
	}{
		{"mygo://localhost/", roleDashboard},
		{"mygo://localhost", roleDashboard},
		{"mygo://localhost/?a=1", roleDashboard},
		{"http://mygo.localhost/", roleDashboard},
		{"http://mygo.localhost", roleDashboard},
		{"mygo://localhost/settings", roleSettings},
		{"mygo://localhost/settings/", roleSettings},
		{"http://mygo.localhost/settings?tab=1", roleSettings},
		{"mygo://localhost/login?from=settings", roleLogin},
		{"http://mygo.localhost/login", roleLogin},
		{"https://zy-eclass.bit.edu.cn/user/index", roleNone},
		{"about:blank", roleNone},
		{"", roleNone},
	}
	for _, c := range cases {
		if got := roleOfURL(c.url); got != c.want {
			t.Errorf("roleOfURL(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}

// 跳转规则:设置页「返回」关掉自己回到已有速查窗口;
// 速查页点「设置」只前置已有设置窗口;没有冲突就放行(窗口换页换角色)。
func TestNavDecision(t *testing.T) {
	cases := []struct {
		name   string
		cur    winRole
		target winRole
		other  bool
		want   navAction
	}{
		{"设置→返回,已有速查窗口", roleSettings, roleDashboard, true, navDismissCurrent},
		{"设置→返回,没有速查窗口", roleSettings, roleDashboard, false, navAllow},
		{"速查→设置,已有设置窗口", roleDashboard, roleSettings, true, navFocusOther},
		{"速查→设置,没有设置窗口", roleDashboard, roleSettings, false, navAllow},
		{"同页跳转(锚点/参数)", roleSettings, roleSettings, true, navAllow},
		{"登录页不算站内角色", roleSettings, roleNone, true, navAllow},
		{"登录页跳回速查(没有速查窗口):放行,窗口变成速查", roleLogin, roleDashboard, false, navAllow},
		{"登录页跳回速查(有速查窗口):网页兜底时关掉登录窗口回到速查", roleLogin, roleDashboard, true, navDismissCurrent},
		{"窗口刚建好(about:blank)", roleNone, roleSettings, false, navAllow},
	}
	for _, c := range cases {
		if got := navDecision(c.cur, c.target, c.other); got != c.want {
			t.Errorf("%s: navDecision(%v,%v,%v) = %v, want %v",
				c.name, c.cur, c.target, c.other, got, c.want)
		}
	}
}

// appPath 只认本站两种写法,别把 mygo.localhost.evil 之类的域名当成自己。
func TestAppPath(t *testing.T) {
	if p, ok := appPath("mygo://localhost/settings"); !ok || p != "/settings" {
		t.Fatalf("appPath 自定义协议 = %q,%v", p, ok)
	}
	if _, ok := appPath("http://mygo.localhost.evil/settings"); ok {
		t.Fatal("相似域名不应被当成本站")
	}
	if _, ok := appPath("https://example.com/"); ok {
		t.Fatal("外站不应被当成本站")
	}
}
