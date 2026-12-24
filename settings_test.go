package main

import (
	"strings"
	"sync"
	"testing"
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

// 原生设置页的保存路径:非法时间被拒;合法保存后凭据加密落盘、明文不落盘。
func TestRealSaveSettingsForm(t *testing.T) {
	withTempSettings(t)
	// 固定一个已知起点(默认值里 AutoCheck 取决于本机有没有计划任务)
	if err := writeSettings(Settings{CheckTime: "09:00", CloseBehavior: closeBehaviorTray, AutoLogin: true}); err != nil {
		t.Fatalf("写初始设置失败:%v", err)
	}
	settingsOnce = sync.Once{}

	if _, err := realSaveSettingsForm(settingsForm{
		CheckTime: "25:00", CloseBehavior: closeBehaviorTray,
	}); err == nil {
		t.Fatal("非法检测时间应被拒绝")
	}
	if cur := currentSettings(); cur.AutoCheck || cur.CheckTime != "09:00" {
		t.Fatalf("被拒的保存不该改动设置:%+v", cur)
	}

	view, err := realSaveSettingsForm(settingsForm{
		AutoCheck:     true,
		CheckTime:     "07:30",
		CloseBehavior: closeBehaviorExit,
		AutoLogin:     true,
		SchoolSid:     " 1120231337 ",
		Password:      "pw-for-test",
	})
	if err != nil {
		t.Fatalf("保存失败:%v", err)
	}
	if !view.HasPassword || view.SchoolSid != "1120231337" {
		t.Fatalf("返回的视图不对:%+v", view)
	}

	// 回到进程视角核对落盘结果(重新读盘,不走内存缓存)
	settingsOnce = sync.Once{}
	cur := currentSettings()
	if !cur.AutoCheck || cur.CheckTime != "07:30" || cur.CloseBehavior != closeBehaviorExit {
		t.Fatalf("普通字段没落盘:%+v", cur)
	}
	if cur.SchoolSid != "1120231337" || !cur.AutoLogin {
		t.Fatalf("学号/自动登录没落盘:%+v", cur)
	}
	if cur.PasswordEnc == "" || strings.Contains(cur.PasswordEnc, "pw-for-test") {
		t.Fatalf("密码必须是密文,实际 %q", cur.PasswordEnc)
	}
	if sid, pwd, ok := autoLoginCreds(); !ok || sid != "1120231337" || pwd != "pw-for-test" {
		t.Fatalf("保存的凭据应能解出来,实际 (%q,%q,%v)", sid, pwd, ok)
	}
}

// 登录向导的凭据保存规则(原网页版 saveCreds 的直接版):
// 只填一项不落盘;两项都填才存(去掉首尾空白、密码密文)。
func TestRealSaveLoginCreds(t *testing.T) {
	withTempSettings(t)

	// 只填学号:判为部分填写,不该落盘,也不该启用
	enabled, partial, err := realSaveLoginCreds("1120231337", "")
	if err != nil {
		t.Fatalf("只填学号不应报错:%v", err)
	}
	if enabled || !partial {
		t.Fatalf("只填学号应判为部分填写:enabled=%v partial=%v", enabled, partial)
	}
	if cur := currentSettings(); cur.SchoolSid != "" || cur.PasswordEnc != "" {
		t.Fatalf("只填一项时不该落盘,实际 %+v", cur)
	}

	// 两项都空且没有已保存凭据:按网页登录走
	if enabled, partial, err := realSaveLoginCreds("", ""); err != nil || enabled || partial {
		t.Fatalf("空表单且无已保存凭据应直接放行:enabled=%v partial=%v err=%v", enabled, partial, err)
	}

	// 两项都填:存进设置,学号去空白,密码是密文
	enabled, partial, err = realSaveLoginCreds(" 1120231337 ", "pw-for-test")
	if err != nil {
		t.Fatalf("保存凭据失败:%v", err)
	}
	if !enabled || partial {
		t.Fatalf("两项都填应启用自动登录:enabled=%v partial=%v", enabled, partial)
	}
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

	// 已有凭据时:两项都空 = 沿用;预填学号+密码留空 = 沿用;只填密码 = 用已保存学号补全
	if enabled, partial, err := realSaveLoginCreds("", ""); err != nil || !enabled || partial {
		t.Fatalf("已有凭据时空表单应沿用:enabled=%v partial=%v err=%v", enabled, partial, err)
	}
	if enabled, partial, err := realSaveLoginCreds("1120231337", ""); err != nil || !enabled || partial {
		t.Fatalf("学号没变+密码留空应沿用:enabled=%v partial=%v err=%v", enabled, partial, err)
	}
	if enabled, partial, err := realSaveLoginCreds("", "pw-new"); err != nil || !enabled || partial {
		t.Fatalf("只填密码应补全学号:enabled=%v partial=%v err=%v", enabled, partial, err)
	}
	settingsOnce = sync.Once{}
	if sid, pwd, ok := autoLoginCreds(); !ok || sid != "1120231337" || pwd != "pw-new" {
		t.Fatalf("只填密码应换掉密码且保留学号,实际 (%q,%q,%v)", sid, pwd, ok)
	}
}
