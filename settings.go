package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// settings.html 打入 exe:设置页(自动巡检、关闭窗口行为)
//
//go:embed web/settings.html
var settingsHTML string

const (
	closeBehaviorTray = "tray" // 关闭窗口 -> 服务留在托盘
	closeBehaviorExit = "exit" // 关闭窗口 -> 退出程序
	defaultCheckTime  = "09:00"
)

// Settings 用户设置,保存在程序目录的 settings.json(不可写时回退到
// %LOCALAPPDATA%\YanhektDDL),不上传。
type Settings struct {
	AutoCheck     bool   `json:"auto_check"`     // 是否启用每日自动检测(Windows 计划任务)
	CheckTime     string `json:"check_time"`     // "HH:MM",24 小时制
	CloseBehavior string `json:"close_behavior"` // tray / exit

	// 自动登录(默认开,但只有填齐学号 + 密码才真正生效):用保存的凭据在
	// headless 浏览器里填统一身份认证页。密码不落明文:
	// PasswordEnc 存 protectSecret(DPAPI) 加密后的 base64。
	AutoLogin   bool   `json:"auto_login"`
	SchoolSid   string `json:"school_sid,omitempty"`
	PasswordEnc string `json:"password_enc,omitempty"`

	// SessionCookiesEnc 乐学(及其背后的北理工统一身份认证)的会话 cookie,
	// DPAPI 加密后的 JSON。有它就能不起浏览器直接抓:整轮扫描 61 个请求并发打
	// 约 1-2 秒,走浏览器要 3.4 秒;CAS/Keycloak 的 cookie 也一并存着,
	// 会话过期时还能纯 HTTP 静默续期。详见 session_jar.go。
	SessionCookiesEnc string `json:"session_cookies_enc,omitempty"`
}

// SettingsView 给前端的只读视图:不包含任何密文,只告知「有没有存密码」。
type SettingsView struct {
	AutoCheck     bool   `json:"auto_check"`
	CheckTime     string `json:"check_time"`
	CloseBehavior string `json:"close_behavior"`
	AutoLogin     bool   `json:"auto_login"`
	SchoolSid     string `json:"school_sid"`
	HasPassword   bool   `json:"has_password"`
}

func (s Settings) view() SettingsView {
	return SettingsView{
		AutoCheck:     s.AutoCheck,
		CheckTime:     s.CheckTime,
		CloseBehavior: s.CloseBehavior,
		AutoLogin:     s.AutoLogin,
		SchoolSid:     s.SchoolSid,
		HasPassword:   s.PasswordEnc != "",
	}
}

// applyCredentials 把设置页提交的明文密码换成密文再入库。
// 密码为空且没有勾选「清除」时沿用旧密文 —— 否则每次改检测时间都会把
// 已保存的密码抹掉。
func applyCredentials(old Settings, in Settings, plainPassword string, clear bool) (Settings, error) {
	next := in
	next.PasswordEnc = old.PasswordEnc
	if clear {
		next.PasswordEnc = ""
	}
	if strings.TrimSpace(plainPassword) != "" {
		enc, err := protectSecret(plainPassword)
		if err != nil {
			return next, err
		}
		next.PasswordEnc = enc
	}
	return next, nil
}

var (
	settingsMu      sync.Mutex
	settingsData    *Settings
	settingsOnce    sync.Once
	settingsWriteMu sync.Mutex
)

// checkTimeRE 24 小时制 HH:MM
var checkTimeRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func validCheckTime(s string) bool { return checkTimeRE.MatchString(s) }

// altSettingsPath 程序目录不可写时的设置文件回退位置。
func altSettingsPath() string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return ""
	}
	return filepath.Join(local, "YanhektDDL", "settings.json")
}

// defaultSettings 首次运行(没有 settings.json)时的默认值:
// 沿用安装时是否已注册巡检任务,关闭窗口沿用“留在托盘”。
func defaultSettings() Settings {
	return Settings{
		AutoCheck:     taskExists(),
		CheckTime:     defaultCheckTime,
		CloseBehavior: closeBehaviorTray,
		// 自动登录默认开:真正的开关是「有没有保存凭据」——没填学号密码时
		// autoLoginCreds() 仍返回 false,行为与关闭完全一致(见 autologin.go)。
		AutoLogin: true,
	}
}

func normalizeSettings(s Settings) (Settings, error) {
	if !validCheckTime(s.CheckTime) {
		return s, errors.New("检测时间格式无效,应为 HH:MM")
	}
	switch s.CloseBehavior {
	case closeBehaviorTray, closeBehaviorExit:
	default:
		return s, errors.New("关闭窗口行为无效")
	}
	s.SchoolSid = strings.TrimSpace(s.SchoolSid)
	// 勾着自动登录但凭据不全不报错:默认就是勾上的,新装用户还没填凭据时
	// 也要能保存别的设置。凭据不全时 autoLoginCreds() 返回 false(等于关闭),
	// 设置页会通过 autoLoginCredProblem() 明确告诉用户还差什么。
	return s, nil
}

// currentSettings 读取当前设置(进程内缓存;首次从磁盘加载)。
func currentSettings() Settings {
	settingsOnce.Do(func() {
		s := defaultSettings()
		paths := []string{settingsJSON, altSettingsPath()}
		for _, p := range paths {
			if p == "" {
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			var got Settings
			if json.Unmarshal(b, &got) != nil {
				continue
			}
			if got.CheckTime == "" {
				got.CheckTime = defaultCheckTime
			}
			if got.CloseBehavior == "" {
				got.CloseBehavior = closeBehaviorTray
			}
			if n, err := normalizeSettings(got); err == nil {
				s = n
			}
			break
		}
		settingsMu.Lock()
		settingsData = &s
		settingsMu.Unlock()
	})
	settingsMu.Lock()
	defer settingsMu.Unlock()
	return *settingsData
}

// replaceSettingsCache 把内存里的设置副本换成 s。
// writeSettings 只落盘不改内存,会话 cookie 这类「程序自己改的设置」要用它同步,
// 否则设置页下一次保存会拿着旧副本把新值覆盖掉。
func replaceSettingsCache(s Settings) {
	settingsMu.Lock()
	settingsData = &s
	settingsMu.Unlock()
}

// writeSettings 原子写入(先写临时文件再改名);程序目录不可写时回退到
// %LOCALAPPDATA%\YanhektDDL,保证便携版放在只读目录也能保存设置。
func writeSettings(s Settings) error {
	// 串行化:后台刷新(采集 http 客户端会顺手存会话 cookie)与设置页保存
	// 可能同时走到这里,而落盘用的是固定的 .tmp 名字 —— 并发写会互相抢锁、
	// 然后退化到 AppData 那个备用路径上。
	settingsWriteMu.Lock()
	defer settingsWriteMu.Unlock()

	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')

	paths := []string{settingsJSON, altSettingsPath()}
	var lastErr error
	for _, p := range paths {
		if p == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			lastErr = err
			continue
		}
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			lastErr = err
			continue
		}
		if err := os.Rename(tmp, p); err != nil {
			os.Remove(tmp)
			lastErr = err
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的设置文件位置")
	}
	return lastErr
}

// saveSettings 校验并应用设置:先确保计划任务与设置一致,再落盘。
// 计划任务创建失败时不保存,避免界面显示“已开启”但实际不会巡检。
func saveSettings(in Settings) error {
	s, err := normalizeSettings(in)
	if err != nil {
		return err
	}
	if s.AutoCheck {
		if err := installTaskAt(s.CheckTime); err != nil {
			return err
		}
	} else if taskExists() {
		if err := uninstallTask(); err != nil {
			return err
		}
	}
	if err := writeSettings(s); err != nil {
		return err
	}
	settingsMu.Lock()
	settingsData = &s
	settingsMu.Unlock()
	return nil
}

// syncAutoCheck 启动时让计划任务向设置看齐:开启则补建缺失的任务,
// 关闭则删除已存在的任务。用户手工删掉任务后,下次启动会按设置恢复。
func syncAutoCheck() {
	s := currentSettings()
	if s.AutoCheck {
		if !taskExists() {
			if err := installTaskAt(s.CheckTime); err != nil {
				logger.Printf("[设置] 注册自动巡检任务失败:%v", err)
			} else {
				logger.Printf("[设置] 已按设置注册每天 %s 的自动巡检", s.CheckTime)
			}
		}
		return
	}
	if taskExists() {
		if err := uninstallTask(); err != nil {
			logger.Printf("[设置] 删除自动巡检任务失败:%v", err)
		} else {
			logger.Printf("[设置] 自动巡检已关闭,已删除计划任务")
		}
	}
}
