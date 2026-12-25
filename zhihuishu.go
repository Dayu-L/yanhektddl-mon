package main

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------- 智慧树(在线学堂)
//
// 覆盖范围:学生首页「智慧课程」卡片下的作业测试 / 考试 / 话题讨论。
// 接口形态与实测结论见 docs/zhihuishu-api.md,要点:
//
//	· 登录态就是 CAS Cookie(域 .zhihuishu.com),没有 token;页面内
//	  fetch 带上 credentials 即可,无需模拟登录。
//	· 所有 /gateway/t/* 要求参数 secretStr = base64(AES-128-CBC-PKCS7(JSON))。
//	  学生首页网关(onlineservice-api)的 key/iv 是编译进前端的常量,
//	  在 Go 侧直接算(见 aesSecret / zhsSiteAESKey)。
//	· 智慧课程任务接口(kg-run-student)的签名由页面主世界的
//	  window.yxyz(payload, await window.labc(6)) 现算(RSA 包住会话密钥),
//	  无法离线复现,因此必须在智慧课程域内的页面里执行 JS(chromedp 的
//	  Runtime.evaluate 默认就在主世界,可直接拿到这两个全局函数)。
//
// 本文件只包含后端抓取逻辑;共享课(共享学分课)的作业/考试另行接入。

const (
	// 学生首页:智慧课程列表从这里取(网关是 onlineservice-api)
	zhsHomeURL = "https://onlineweb.zhihuishu.com/onlinestuh5"
	// 智慧课程页面来源:任务接口的签名 SDK 只在该域的页面里可用
	zhsAICourseOrigin = "https://ai-smart-course-student-pro.zhihuishu.com"
	// 登录直链:service 指回智慧课程域,登录完直接落在数据页。
	// 参数就是站点自己从智慧课程域跳登录时用的那套(实测重定向落地页逐字比对过),
	// 比「先开学生首页等它自己跳登录」省一次整页加载。
	zhsLoginEntryURL = "https://login.zhihuishu.com/?source=20&service=" +
		"https%3A%2F%2Fai-smart-course-student-pro.zhihuishu.com%2F"
	// 课程列表接口(返回 courseId / classId / linkUrl 等)
	zhsAICourseAPI = "https://onlineservice-api.zhihuishu.com/gateway/t/v1/student/queryStudentAICourseList"
	// 登录态探测接口:rt:true / rt:false。
	// 实测(2026-12,用真实登录后的 cookie 对照):
	//   · 带 CAS cookie → {"rt":true}(254ms;热 80ms);
	//   · 无 cookie / 假 cookie → {"rt":false};
	//   · 对智慧课程域放开了 CORS(Access-Control-Allow-Origin 回显),页面内也能用。
	zhsLoginCheckAPI = "https://user.zhihuishu.com/zhsuser/login/isLogin"
	// 任务列表接口:taskType 1=作业测试 2=考试 3=话题讨论
	//              status  0=未完成/进行中 1=已完成/已结束
	zhsAITaskAPI = "https://kg-run-student.zhihuishu.com/student/gateway/t/task/taskList"

	// 学生首页网关的 AES 密钥:前端 bundle 里的常量。
	// 平台换包后若所有接口都报「aes加密参数异常」,先回来核对这两个值。
	zhsSiteAESKey = "7q9oko0vqb3la20r"
	zhsSiteAESIv  = "1g3qqdh4jvbskb9x"
)

// 智慧课程任务类型(接口的 taskType 字段)
const (
	zhsTaskHomework = 1
	zhsTaskExam     = 2
	zhsTaskTopic    = 3
)

// Item.Kind 取值。与乐学的 homework/exam 分开,便于报告里区分来源,
// 中文名见 report.go 的 kindNames。
const (
	kindAIHomework = "ai_homework"
	kindAIExam     = "ai_exam"
	kindAITopic    = "ai_topic"
)

// zhsZYPrefix 智慧树课程在快照里的 zy 前缀。
// 乐学用数字 course_id,这里加前缀避免两套课程 id 撞车(忽略清单的
// key 是 "zy#任务id",撞车会导致误忽略)。
const zhsZYPrefix = "zhs:ai:"

// errZhsNotLoggedIn 智慧树未登录(或签名 SDK 未加载):调用方跳过本平台,不影响乐学。
var errZhsNotLoggedIn = errors.New("智慧树未登录")

// ---------------------------------------------------------------- 签名参数

// aesSecret 按智慧树网关的要求加密请求参数:
// base64(AES-128-CBC(PKCS7(JSON(payload)))),key/iv 见 zhsSiteAESKey/IV。
//
// 校验方式(写实现时请用单测锁住):aesSecret("{}", ...) 必须等于
// "yaVfYIJIdqrHDXsDL3vsYw==",该值取自站点真实请求。
func aesSecret(payload, key, iv string) (string, error) {
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return "", fmt.Errorf("AES 密钥无效:%w", err)
	}
	if len(iv) != block.BlockSize() {
		return "", fmt.Errorf("iv 应为 %d 字节,实际 %d", block.BlockSize(), len(iv))
	}
	pt := []byte(payload)
	pad := block.BlockSize() - len(pt)%block.BlockSize()
	for i := 0; i < pad; i++ {
		pt = append(pt, byte(pad))
	}
	ct := make([]byte, len(pt))
	cipher.NewCBCEncrypter(block, []byte(iv)).CryptBlocks(ct, pt)
	return base64.StdEncoding.EncodeToString(ct), nil
}

// ---------------------------------------------------------------- 数据结构

// flexID 兼容同一字段既可能是字符串也可能是数字(课程/班级/任务 id 都是这样),
// 响应里也可能出现 null。
type flexID string

func (f *flexID) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		*f = ""
		return nil
	}
	*f = flexID(strings.Trim(s, `"`))
	return nil
}

// zhsCourse 智慧课程列表项(只保留用得上的字段,字段名与接口一致)
type zhsCourse struct {
	CourseID    flexID `json:"courseId"`
	ClassID     flexID `json:"classId"`
	CourseName  string `json:"courseName"`
	ClassName   string `json:"className"`
	TeacherName string `json:"teacherUserName"`
	SchoolName  string `json:"schoolName"`
	StartTime   string `json:"startTime"`
	EndTime     string `json:"endTime"`
	LinkURL     string `json:"linkUrl"`
}

// zhsTask 智慧课程任务(js.go 的 jsZhsAITasks 已把接口原始字段裁剪成这些)
type zhsTask struct {
	ID     flexID `json:"id"`
	Name   string `json:"name"`
	Desc   string `json:"desc"`
	Type   int    `json:"type"`
	Status int    `json:"status"`
	Start  string `json:"start"`
	End    string `json:"end"`
	ExamID flexID `json:"examId"`
	Reply  *bool  `json:"reply"` // 仅话题讨论:是否已回复
}

// ---------------------------------------------------------------- 映射(纯函数,便于单测)

// zhsCourseToCourse 课程 -> 快照里的 Course。
// 智慧课程也带课程关闭时间(endTime),进「课程开放截止时间」表,
// 靠 Platform 列区分来源。
func zhsCourseToCourse(c zhsCourse) Course {
	return Course{
		Title:    c.CourseName,
		Teacher:  c.TeacherName,
		College:  c.SchoolName,
		ZyID:     zhsZYPrefix + string(c.CourseID),
		EndAt:    endAtFromTime(c.EndTime),
		Platform: platformZhs,
	}
}

// zhsMapUID 从课程链接里取 mapUid(任务页深链需要它;取不到就不带该参数)
func zhsMapUID(linkURL string) string {
	u, err := url.Parse(strings.TrimSpace(linkURL))
	if err != nil {
		return ""
	}
	return u.Query().Get("mapUid")
}

// zhsTaskURL 任务的跳转地址:课程「任务·作业·考试」页 + 类型筛选。
func zhsTaskURL(c zhsCourse, taskType int) string {
	base := fmt.Sprintf("%s/singleCourse/taskAndExam/%s/%s",
		zhsAICourseOrigin, c.CourseID, c.ClassID)
	q := url.Values{}
	q.Set("taskType", strconv.Itoa(taskType))
	q.Set("activeKey", "TaskAndExam")
	if uid := zhsMapUID(c.LinkURL); uid != "" {
		q.Set("mapUid", uid)
	}
	return base + "?" + q.Encode()
}

// zhsItemFromTask 把一条任务映射成报告用的 Item。
//
// 完成状态判定:
//   - 作业/考试:查询侧 status(0=未完成 1=已完成)即结论,直接采信;
//   - 话题讨论:接口的 status 表示讨论本身「进行中/已结束」,与「我是否回复」
//     无关,所以用 taskDiscussionVO.isReply 判定;未回复的即使讨论已结束也算未完成
//     (这正是需要提醒的漏交)。
func zhsItemFromTask(c zhsCourse, t zhsTask, queryStatus int) Item {
	kind := kindAIHomework
	switch t.Type {
	case zhsTaskExam:
		kind = kindAIExam
	case zhsTaskTopic:
		kind = kindAITopic
	}
	done := queryStatus == 1
	if t.Type == zhsTaskTopic {
		done = t.Reply != nil && *t.Reply
	}
	status := statusUndone
	if done {
		status = statusDone
	}
	desc := strings.TrimSpace(t.Desc)
	if t.Type == zhsTaskTopic {
		if t.Reply != nil && *t.Reply {
			desc = "已回复。" + desc
		} else {
			desc = "未回复。" + desc
		}
	}
	return Item{
		Zy:     zhsZYPrefix + string(c.CourseID),
		Kind:   kind,
		ID:     string(t.ID),
		Title:  t.Name,
		End:    t.End,
		SC:     -1,
		Desc:   desc,
		Status: status,
		URL:    zhsTaskURL(c, t.Type),
	}
}

// zhsWantedLists 本次要拉哪些 (taskType, status) 组合。
// 全量扫描:作业/考试的待办侧与「已完成/已结束」侧都拉,与乐学侧口径一致。
// 话题讨论只拉待办侧:已结束的讨论没有提交动作,是否完成由 isReply 判定。
// zhsWantedLists 要拉的任务列表:未完成 + 已完成(作业/考试)+ 话题讨论。
// 全量扫描是唯一模式,已完成那两组一直要 —— 否则速查页看不到已交/漏交。
func zhsWantedLists() [][2]int {
	return [][2]int{
		{zhsTaskHomework, 0},
		{zhsTaskExam, 0},
		{zhsTaskTopic, 0},
		{zhsTaskHomework, 1},
		{zhsTaskExam, 1},
	}
}

// ---------------------------------------------------------------- 抓取流程

// zhsAuthFailure 判断一次列表请求的失败是否属于「没有有效登录会话」:
// 未登录时网关直接返回 401;有时也会被重定向到 CAS 登录页,拿回 HTML(not-json)。
// 这两种都当未登录处理,好让日志给出「去登录一次」的提示而不是干巴巴的报错。
func zhsAuthFailure(why string) bool {
	low := strings.ToLower(why)
	return strings.Contains(low, "401") ||
		strings.Contains(low, "403") ||
		strings.Contains(low, "not-json") ||
		strings.Contains(low, "http 302") ||
		strings.Contains(low, "login-page") ||
		strings.Contains(low, "unauthorized") ||
		strings.Contains(why, "未登录") ||
		strings.Contains(why, "登录失效") ||
		strings.Contains(why, "登录状态失效") ||
		strings.Contains(why, "登录已过期") ||
		strings.Contains(why, "重新登录")
}

// zhsSecret 学生首页网关的 secretStr。payload 固定为空对象:本程序只用它
// 做「课程列表」和「登录态探测」两类请求。
func zhsSecret() (string, error) {
	return aesSecret("{}", zhsSiteAESKey, zhsSiteAESIv)
}

// zhsLoginProbe 在智慧树自家域的页面里问一次「有没有用户信息」。
// 返回 (已登录, 原因);原因只用于日志与设置页展示。
//
// 忙等只发生在「页面刚换、上下文还没就绪」这一瞬间,故间隔取 200ms
// (导航已经由 navigateReady 等过,正常情况下第一次就出结果)。
func zhsLoginProbe(s *browserSession) (bool, string) {
	var why string
	for attempt := 0; attempt < 3; attempt++ {
		ok, w, err := zhsLoginProbeOnce(s)
		if err == nil {
			if ok {
				return true, ""
			}
			why = w
			// 登录页 / 没有用户信息:已是明确结论,不必等 JS 上下文
			if w != "not-json" {
				return false, w
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if why == "" {
		why = "no-result"
	}
	return false, why
}

// zhsLoginProbeOnce 执行一次页面内探测。
// eval 用短超时:登录页偶尔会弹原生对话框(alert/confirm),那种情况下
// Runtime.evaluate 会一直挂到对话框被关掉 —— 不能让它拖住整个登录轮询。
func zhsLoginProbeOnce(s *browserSession) (bool, string, error) {
	out, err := s.evalWithin("("+jsZhsLoginReady+")()", zhsProbeEvalTO)
	if err != nil {
		return false, "", err
	}
	var res struct {
		OK  bool   `json:"ok"`
		Why string `json:"why"`
	}
	if json.Unmarshal([]byte(out), &res) != nil {
		return false, "not-json", nil
	}
	if res.OK {
		return true, "", nil
	}
	if res.Why == "" {
		res.Why = "no-result"
	}
	return false, res.Why, nil
}

// pollZhsLogin 轮询「智慧树登录完成没」,直到登录、超时或窗口被关掉。
//
// 两条判据一起用:
//  1. 页面内 fetch getLoginUserInfo —— 最直接,但只在「非登录页」的智慧树域上能用
//     (在 login.zhihuishu.com 上会被 jsZhsLoginReady 直接判成 login-page);
//  2. 把浏览器 cookie 只读地收进会话罐(约 5ms),再用纯 HTTP 问一次(约 70ms)。
//
// 第 2 条不是冗余:扫码/新窗口登录完成后,cookie 已经生效,但**当前标签页很可能
// 还停在登录页**(跨域 fetch 不通,页面探测只会一直回 login-page),
// 或者登录根本是在另一个标签页里完成的。只看页面就会一路白等到超时 —— 实际踩到了。
func pollZhsLogin(s *browserSession, timeout time.Duration) bool {
	start := time.Now()
	deadline := start.Add(timeout)
	lastWhy := ""
	lastNote := start
	var failingSince time.Time
	for time.Now().Before(deadline) {
		ok, why, err := zhsLoginProbeOnce(s)
		switch {
		case err != nil:
			// 页面正在跳转(或已被关掉):连续 pollFailTO 拿不到上下文才重开,
			// 否则重开会把用户刚输进去的账号密码刷掉。
			if failingSince.IsZero() {
				failingSince = time.Now()
			}
			if time.Since(failingSince) >= pollFailTO {
				if rerr := s.resetTab(); rerr == nil {
					_ = s.navigateFast(zhsLoginEntryURL)
					s.bringToFront()
				}
				failingSince = time.Time{}
			}
		case ok:
			logger.Printf("[智慧树] 登录完成(页面探测)")
			return true
		default:
			failingSince = time.Time{}
			if why != lastWhy {
				logger.Printf("[智慧树] 等待登录:%s(页面 %s)", why, s.pageHost())
				lastWhy = why
			}
		}

		// 会话罐判据:与页面停在哪无关,只看浏览器里的 cookie 有没有生效
		if cerr := captureCookiesFromBrowser(s); cerr == nil {
			if ok, sure := zhsLoginStateHTTP(); sure && ok {
				logger.Printf("[智慧树] 登录完成(会话罐探测,页面仍在 %s)", s.pageHost())
				return true
			}
		}
		// 每 15 秒给一次进度:设置页与 server.log 都能看出「它在等,没卡死」
		if time.Since(lastNote) >= 15*time.Second {
			lastNote = time.Now()
			waited := int(time.Since(start).Seconds())
			host := s.pageHost()
			setLoginMessage(fmt.Sprintf("等待「智慧树」登录中(已等 %d 秒,页面停在 %s)", waited, host))
			logger.Printf("[智慧树] 等待登录中:已等 %d 秒,页面 %s,最后状态 %s", waited, host, lastWhy)
		}
		time.Sleep(zhsPollGap)
	}
	logger.Printf("[智慧树] 等待登录超时(%s),最后看到的状态:%s", timeout, lastWhy)
	return false
}

// zhsLoginStateHTTP 用会话罐里的智慧树 cookie 纯 HTTP 探一次登录态。
// 实测 55-250ms,而「开页面再 eval」要 0.5-6.5 秒。
//
// 判据是 `zhsuser/login/isLogin` 的 rt 字段。**不要用 getLoginUserInfo**:
// 实测它对机构登录(CAS)的有效会话也一律回 HTTP 200 + code:403 + result:null,
// 拿它判登录会出现「明明登录成功却一直等到超时」。
//
// 返回 (已登录, 结论是否可信):罐里没有可用的智慧树 cookie、或请求本身失败时
// 不可信,调用方回落到页面探测。
//
// 注意平台的习惯:未登录不是 401,而是 **HTTP 200 + code=403/message=未登录、
// result 为 null**。所以这里只能看 result,不能看状态码。
func zhsLoginStateHTTP() (bool, bool) {
	jar := sessionCookies()
	u, err := url.Parse(zhsLoginCheckAPI)
	if err != nil {
		return false, false
	}
	if jar.header(u) == "" {
		return false, false // 罐里没有智慧树凭据(首次运行/升级后),交给页面探测
	}
	req, err := http.NewRequest(http.MethodGet,
		zhsLoginCheckAPI+"?time="+strconv.FormatInt(time.Now().UnixMilli(), 10), nil)
	if err != nil {
		return false, false
	}
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("User-Agent", eclassUA) // 与乐学那边同一条 UA:平台按 cookie 鉴权,不看 UA
	resp, err := newSessionClient().Do(req)
	if err != nil {
		logger.Printf("[智慧树] 纯 HTTP 探测失败(%v),转页面探测", err)
		return false, false
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		logger.Printf("[智慧树] 纯 HTTP 探测 HTTP %d,转页面探测", resp.StatusCode)
		return false, false
	}
	if loggedIn, sure := zhsParseLoginCheck(body); sure {
		return loggedIn, true
	}
	logger.Printf("[智慧树] 纯 HTTP 探测响应不是 JSON(%q),转页面探测", head(string(body), 120))
	return false, false
}

// zhsParseLoginCheck 判定一次 login/isLogin 应答。
// `{"rt":true}` 已登录,`{"rt":false}` 明确未登录;不是 JSON、或没带 rt 字段
// (被风控/网关拦成 HTML、接口改版)就算「不可信」,交给页面探测。
func zhsParseLoginCheck(body []byte) (loggedIn, sure bool) {
	var res struct {
		RT *bool `json:"rt"`
	}
	if json.Unmarshal(body, &res) != nil || res.RT == nil {
		return false, false
	}
	return *res.RT, true
}

// openZhsAIPage 把浏览器停到智慧课程域(签名 SDK 与三个网关的 CORS 都在这里)。
// 已在目标页就不重复导航:登录成功后站点会把人送回这个域,再导航一次纯属白等。
func openZhsAIPage(s *browserSession) error {
	if s.atURL(zhsAICourseOrigin + "/") {
		return nil
	}
	return s.navigateReady(zhsAICourseOrigin + "/")
}

// zhsProbe 探测智慧树登录态。
//
// 优先纯 HTTP(会话罐里有智慧树 cookie 时 50-200ms,连页面都不开);罐里没有
// (第一次登录、或升级到本版本后第一次运行)才开页面探一次,探完把 cookie 收进
// 罐,下次开始就走快路径。
func zhsProbe(s *browserSession) (bool, error) {
	if ok, sure := zhsLoginStateHTTP(); sure {
		return ok, nil
	}
	if s == nil {
		return false, errNotLoggedIn
	}
	if err := openZhsAIPage(s); err != nil {
		return false, err
	}
	ok, why := zhsLoginProbe(s)
	// 不管登没登录都把 cookie 收进罐:登录了下次走纯 HTTP;没登录下次探测
	// 也能 50ms 给结论,不用为「看一眼」再开页面。
	// 这里浏览器是刚被导航过的(它自己会续写 cookie),所以采信浏览器那份。
	if cerr := captureCookiesFromBrowser(s); cerr != nil {
		logger.Printf("[智慧树] 保存浏览器会话失败:%v", cerr)
	}
	if ok {
		return true, nil
	}
	if zhsLooksLoggedOut(why) {
		return false, nil
	}
	return false, fmt.Errorf("智慧树登录探测:%s", why)
}

// zhsLooksLoggedOut 判断一次探测失败是不是「确实没登录」。
// 注意不能按「课程列表为空」判:未登录时列表接口也可能回 200 + 空数组。
func zhsLooksLoggedOut(why string) bool {
	return why == "no-user" || why == "no-result" || zhsAuthFailure(why)
}

// probeZhs 给设置页「检查登录状态」用的轻量探测:把原因整理成给人看的句子。
func probeZhs(s *browserSession) (bool, string) {
	ok, err := zhsProbe(s)
	if ok {
		return true, ""
	}
	if err == nil {
		return false, "未登录或会话已失效,本次不抓智慧课程"
	}
	return false, "探测异常(网络或接口改动):" + err.Error()
}

// evalZhsAICourses 在学生首页里取智慧课程列表。
// secretStr 由 Go 侧算好传进去;页面 JS 只负责带 Cookie 发请求。
func evalZhsAICourses(s *browserSession, secret string) ([]zhsCourse, error) {
	arg, _ := json.Marshal(secret)
	var lastWhy string
	// 导航刚回来时 JS 上下文可能还没就绪,重试几次;明确失败(如未登录)则直接返回
	for attempt := 0; attempt < 3; attempt++ {
		out, err := s.eval("(" + jsZhsAICourses + ")(" + string(arg) + ")")
		if err == nil {
			var res struct {
				OK      bool        `json:"ok"`
				Why     string      `json:"why"`
				Courses []zhsCourse `json:"courses"`
			}
			if json.Unmarshal([]byte(out), &res) == nil {
				if res.OK {
					return res.Courses, nil
				}
				if zhsAuthFailure(res.Why) {
					return nil, fmt.Errorf("%w(%s)", errZhsNotLoggedIn, res.Why)
				}
				if res.Why != "" {
					lastWhy = res.Why
					return nil, fmt.Errorf("智慧树课程列表:%s", res.Why)
				}
			}
		}
		time.Sleep(700 * time.Millisecond)
	}
	if lastWhy != "" {
		return nil, fmt.Errorf("智慧树课程列表:%s", lastWhy)
	}
	return nil, errZhsNotLoggedIn
}

// evalZhsAITasks 在智慧课程页面里拉一门课的任务列表。
// 依赖页面主世界的 window.labc / window.yxyz(SDK 未加载时返回 ok=false)。
func evalZhsAITasks(s *browserSession, courseID string, lists [][2]int) (map[string][]zhsTask, error) {
	courseArg, _ := json.Marshal(courseID)
	listArg, _ := json.Marshal(lists)
	var lastWhy string
	for attempt := 0; attempt < 3; attempt++ {
		out, err := s.eval("(" + jsZhsAITasks + ")(" + string(courseArg) + "," + string(listArg) + ")")
		if err == nil {
			var res struct {
				OK    bool                 `json:"ok"`
				Why   string               `json:"why"`
				Lists map[string][]zhsTask `json:"lists"`
				Errs  map[string]string    `json:"errs"`
			}
			if json.Unmarshal([]byte(out), &res) == nil {
				if res.OK {
					for k, msg := range res.Errs {
						logger.Printf("[智慧树] 任务列表 %s 失败:%s", k, msg)
					}
					return res.Lists, nil
				}
				if res.Why != "" {
					lastWhy = res.Why
					return nil, fmt.Errorf("%s", res.Why)
				}
			}
		}
		time.Sleep(700 * time.Millisecond)
	}
	if lastWhy != "" {
		return nil, errors.New(lastWhy)
	}
	return nil, errZhsNotLoggedIn
}

// collectZhihuishu 抓取智慧树两个子数据源:共享课(学分课)与智慧课程。
//
// 全程「尽力而为」:未登录直接返回 errZhsNotLoggedIn(由调用方弹登录);
// 某个子源接口异常只记日志、另一个照抓 —— 不能因为一个子源拖死整个智慧树。
// 注意:本函数会把浏览器导航到智慧树域,应在乐学采集之后调用。
func collectZhihuishu(s *browserSession) ([]Course, []Item, error) {
	// 让浏览器与会话罐对齐(见 syncBrowserCookies):
	//   · 浏览器里的会话 cookie 关窗即丢,罐里那份还在有效期内,要灌回去;
	//   · 但不能无脑用浏览器覆盖罐 —— 登录流程结束后浏览器会被 kill 掉,
	//     Chromium 可能还没把新 cookie 落盘,下一个浏览器恢复出来的是旧会话。
	syncBrowserCookies(s, "zhihuishu.com")
	// 罐里有凭据且服务端明确说没登录:直接上报,不用为「确认一眼」开页面。
	// (未登录时导航去智慧课程域只会被甩到登录页,白花 0.3-4 秒)
	if ok, sure := zhsLoginStateHTTP(); sure && !ok {
		return nil, nil, fmt.Errorf("%w(会话罐探测)", errZhsNotLoggedIn)
	}
	// 全程停在智慧课程域(ai-smart-course-student-pro):
	//   · 它的 SPA 不会像学生首页那样被弹到 passport 登录页(实测学生首页加载后
	//     会跳孤,导致后续请求跨域失败);
	//   · 共享课的三个网关 + 智慧课程列表 + kg-* 任务接口在这个域下 CORS 都通,且
	//     window.labc / window.yxyz 已就位。
	if err := openZhsAIPage(s); err != nil {
		return nil, nil, fmt.Errorf("打开智慧树失败:%w", err)
	}
	// 抓完把浏览器里的 cookie(含 CAS/网关会话)收进会话罐:下次登录探测走纯 HTTP,
	// 不必为了「看一眼有没有登录」再开一次页面。
	defer func() {
		if cerr := captureCookiesFromBrowser(s); cerr != nil {
			logger.Printf("[智慧树] 保存浏览器会话失败:%v", cerr)
		}
	}()

	type shareOut struct {
		courses []Course
		items   []Item
		err     error
	}
	var so shareOut
	var ac []Course
	var ai []Item
	var aerr error

	// 共享课与智慧课程并行:共享课的网关预热要占一个页面,智慧课程必须在主标签页
	// 跑(签名 SDK 在页面主世界)。预热实测 0.5-2 秒,串行做就是白等,所以另开
	// 一个标签页专门负责预热与共享课;可见窗口下不开新标签页(别在用户眼前插页面)。
	if s2, terr := s.siblingTab(); terr == nil {
		defer s2.closeTab()
		ch := make(chan shareOut, 1)
		go func() {
			sc, si, serr := collectZhsShare(s2)
			ch <- shareOut{sc, si, serr}
		}()
		ac, ai, aerr = collectZhsAI(s)
		so = <-ch
	} else {
		sc, si, serr := collectZhsShare(s)
		so = shareOut{sc, si, serr}
		// 预热会把标签页带到作业考试页,智慧课程的 SDK 要回到数据页才有
		if err := openZhsAIPage(s); err != nil {
			logger.Printf("[智慧树] 回到智慧课程页失败:%v", err)
		}
		ac, ai, aerr = collectZhsAI(s)
	}

	// 合并:两个子源都「尽力而为」,但登录失效是全局会话问题,不能因为另一个
	// 子源返回空列表/被解析成空就吞掉;没有数据时任何一侧报错也要如实上报,
	// 绝不把「未登录」记成「已登录」。
	shareLoggedOut := errors.Is(so.err, errZhsNotLoggedIn)
	aiLoggedOut := errors.Is(aerr, errZhsNotLoggedIn)
	if so.err != nil && !shareLoggedOut {
		logger.Printf("[智慧树] 共享课已跳过:%v", so.err)
	}
	if aerr != nil && !aiLoggedOut {
		logger.Printf("[智慧树] 智慧课程已跳过:%v", aerr)
	}
	if shareLoggedOut && so.err != nil {
		return nil, nil, so.err
	}
	if aiLoggedOut && aerr != nil {
		return nil, nil, aerr
	}
	courses := append(append([]Course{}, so.courses...), ac...)
	items := append(append([]Item{}, so.items...), ai...)
	if len(courses) == 0 && len(items) == 0 {
		if so.err != nil {
			return nil, nil, so.err
		}
		if aerr != nil {
			return nil, nil, aerr
		}
		// 未登录/半登录态下列表接口也可能回 HTTP 200 + 空数组(见 docs §1.1)。
		// 两边都空时再确认一次登录态,避免把「已失效」误记成「已登录、0 门课」。
		if ok, sure := zhsLoginStateHTTP(); sure {
			if !ok {
				return nil, nil, fmt.Errorf("%w(列表为空且登录态失效)", errZhsNotLoggedIn)
			}
		} else if s != nil {
			if ok, why := zhsLoginProbe(s); !ok && zhsLooksLoggedOut(why) {
				return nil, nil, fmt.Errorf("%w(%s)", errZhsNotLoggedIn, why)
			}
		}
	}
	return courses, items, nil
}

// collectZhsAI 抓智慧课程(作业测试 / 考试 / 话题讨论)。
// 调用方必须已把浏览器停到智慧课程域(见 collectZhihuishu)。
func collectZhsAI(s *browserSession) ([]Course, []Item, error) {
	secret, err := zhsSecret()
	if err != nil {
		return nil, nil, err
	}
	courses, err := evalZhsAICourses(s, secret)
	if err != nil {
		return nil, nil, err
	}
	if len(courses) == 0 {
		return nil, nil, nil
	}

	// 任务接口靠页面主世界的 window.yxyz / window.labc 签名。这两个全局函数在
	// 智慧课程域的 SPA 页上就已就位(实测首页与课程页都有),因此不需要逐课导航;
	// 万一以后改版只在课程页注入,这里会回侉 no-sdk —— 再按需补一次深链跳转。
	lists := zhsWantedLists()
	var outCourses []Course
	var outItems []Item
	seen := map[string]bool{} // "zy#任务id" -> 已收录(待办侧与已完成侧可能重合)
	for _, c := range courses {
		if c.CourseID == "" {
			continue
		}
		got, err := evalZhsAITasks(s, string(c.CourseID), lists)
		if err != nil {
			// 单门课失败不影响其它课程
			logger.Printf("[智慧树] 课程 %s 任务抓取失败:%v", c.CourseID, err)
			continue
		}
		for _, l := range lists {
			for _, t := range got[fmt.Sprintf("%d:%d", l[0], l[1])] {
				it := zhsItemFromTask(c, t, l[1])
				key := ignoreKey(it.Zy, idString(it.ID))
				if seen[key] {
					continue
				}
				seen[key] = true
				outItems = append(outItems, it)
			}
		}
		outCourses = append(outCourses, zhsCourseToCourse(c))
	}
	return outCourses, outItems, nil
}

// logZhsSkip 统一的「跳过智慧树」日志。登录提示由调用方根据场景决定是否打印
// (可见窗口才能弹登录,定时巡检没人能操作就不啰喗)。
func logZhsSkip(err error) {
	if errors.Is(err, errZhsNotLoggedIn) {
		logger.Printf("[智慧树] 未登录或会话失效(%v),本次不抓取智慧课程", err)
		return
	}
	logger.Printf("[智慧树] 已跳过:%v", err)
}
