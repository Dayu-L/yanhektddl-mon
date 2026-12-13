package main

import "testing"

// 外站链接必须被识别出来交给系统浏览器,应用自己的页面必须留在窗口里。
// (应用页面走 mygo 协议;Windows 上 WebView2 把自定义协议呈现为
//  http://mygo.localhost,两种写法都要认。)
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
