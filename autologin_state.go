package main

// 自动登录失败后的退避状态,保存在程序目录 autologin_state.json
// (不可写时回退 %LOCALAPPDATA%\YanhektDDL),不上传。
//
// 为什么必须落盘而不是只在内存里冷却:保温每 10 分钟跑一次,密码被改过之后
// 内存里的 10 分钟冷却刚好和保温周期持平 —— 等于每小时用错误密码冲撞 6 次,
// 一天上百次,足够把统一身份认证账号刷到锁定;而且进程一重启计数就清零。
// 所以失败次数要持久化,退避按次数指数增长,最后封顶一天一次。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// autoLoginBackoffSteps 连续失败后的冷却时长:第 1/2/3 次之后依次 30 分钟、
// 2 小时、6 小时,第 4 次起固定一天一次 —— 足够让"密码改过忘了更新"的用户
// 在一天内收手,又不至于把偶发的手滑永久锁死(手动登录成功即清零)。
var autoLoginBackoffSteps = []time.Duration{
	30 * time.Minute,
	2 * time.Hour,
	6 * time.Hour,
	24 * time.Hour,
}

// autoLoginStateFile 磁盘格式。
type autoLoginStateFile struct {
	Fails      int    `json:"fails"`                  // 连续失败次数(账号密码被拒)
	LastFailAt string `json:"last_fail_at,omitempty"` // 最近一次失败时间(RFC3339)
}

var autoLoginStateMu sync.Mutex

// altAutoLoginStatePath 程序目录不可写时的回退位置(与 settings 一致)。
func altAutoLoginStatePath() string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return ""
	}
	return filepath.Join(local, "YanhektDDL", "autologin_state.json")
}

func autoLoginStatePaths() []string {
	return []string{filepath.Join(base, "autologin_state.json"), altAutoLoginStatePath()}
}

// loadAutoLoginState 读取退避状态(文件缺失/损坏都按"没有失败过"处理)。
func loadAutoLoginState() autoLoginStateFile {
	autoLoginStateMu.Lock()
	defer autoLoginStateMu.Unlock()
	return loadAutoLoginStateLocked()
}

func loadAutoLoginStateLocked() autoLoginStateFile {
	var st autoLoginStateFile
	for _, p := range autoLoginStatePaths() {
		if p == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if json.Unmarshal(b, &st) != nil {
			return autoLoginStateFile{}
		}
		return st
	}
	return autoLoginStateFile{}
}

// saveAutoLoginStateLocked 原子写盘(调用方持锁)。
func saveAutoLoginStateLocked(st autoLoginStateFile) {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	b = append(b, '\n')
	for _, p := range autoLoginStatePaths() {
		if p == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			continue
		}
		tmp := p + ".tmp"
		if os.WriteFile(tmp, b, 0o644) != nil {
			continue
		}
		if os.Rename(tmp, p) != nil {
			os.Remove(tmp)
			continue
		}
		return
	}
}

// autoLoginBackoff 距离下次可以尝试自动登录还要多久(0 = 现在就可以试)。
func autoLoginBackoff() time.Duration {
	st := loadAutoLoginState()
	if st.Fails <= 0 {
		return 0
	}
	last, err := time.Parse(time.RFC3339, st.LastFailAt)
	if err != nil {
		// 时间戳坏了:保守起见按最后一次退避档位算,但不会永久锁死
		return autoLoginBackoffSteps[len(autoLoginBackoffSteps)-1]
	}
	step := autoLoginBackoffSteps[len(autoLoginBackoffSteps)-1]
	if st.Fails <= len(autoLoginBackoffSteps) {
		step = autoLoginBackoffSteps[st.Fails-1]
	}
	left := time.Until(last.Add(step))
	if left < 0 {
		return 0
	}
	return left
}

// noteAutoLoginFailure 记一次"账号密码被拒",返回新的冷却时长。
func noteAutoLoginFailure() time.Duration {
	autoLoginStateMu.Lock()
	defer autoLoginStateMu.Unlock()
	st := loadAutoLoginStateLocked()
	st.Fails++
	st.LastFailAt = time.Now().In(TZ).Format(time.RFC3339)
	saveAutoLoginStateLocked(st)
	step := autoLoginBackoffSteps[len(autoLoginBackoffSteps)-1]
	if st.Fails <= len(autoLoginBackoffSteps) {
		step = autoLoginBackoffSteps[st.Fails-1]
	}
	return step
}

// noteAutoLoginSuccess 自动登录成功(或用户手动登录成功):清空退避。
func noteAutoLoginSuccess() {
	autoLoginStateMu.Lock()
	defer autoLoginStateMu.Unlock()
	if loadAutoLoginStateLocked().Fails == 0 {
		return
	}
	saveAutoLoginStateLocked(autoLoginStateFile{})
}
