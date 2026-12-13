package main

// 乐学的纯 HTTP 采集:深扫与快路径都不必开浏览器。
//
// 实测依据(docs/zy-cdc-api.md):
//   · 只需要一个 cookie —— 域内的 session(HttpOnly);连 User-Agent 用什么都不影响,
//     Go 默认 UA 也能正常取数,响应与浏览器里 fetch 的逐字节相同。
//   · 15 门课 61 个请求,Go 侧 16~32 并发约 1 秒;浏览器里(起 Edge 1.2s +
//     导航 + JS 6 路并发)要 3.4 秒。所以会话 cookie 有效时完全没有理由起浏览器。
//   · 会话失效时服务端 302 到统一身份认证(Keycloak → sso.bit.edu.cn)。那一段
//     需要页面里的 JS 加密 + 风控参数,纯 HTTP 复刻不了,因此 cookie 过期后仍由
//     浏览器路径(可达自动登录)接手,成功后再把新 cookie 存回来。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

const (
	// eclassHTTPWorkers 课程级并发。实测 16 与 32 差别不大(1.1s vs 1.0s),
	// 再往上收益被服务端吃掉,取 16 更稳妥。
	eclassHTTPWorkers = 16
	eclassHTTPTimeout = 20 * time.Second
	// 页码上限:page_size=100 一页足以覆盖常规课程,超出 5 页说明数据异常,
	// 宁可少抓也不要无限翻页。
	eclassMaxPages = 5
)

// errEclassNotLoggedIn 会话失效(含没有可用 cookie)。区别于网络/解析错误:
// 只有它才应该丢掉保存的 cookie 并回去走浏览器登录。
var errEclassNotLoggedIn = errors.New("乐学会话已失效")

var errEclassNoCookie = errors.New("没有保存的乐学会话")

// eclassClient 一组带会话的乐学请求。
type eclassClient struct {
	client *http.Client
	cookie string
}

func newEclassClient(cookie string) *eclassClient {
	return &eclassClient{
		cookie: cookie,
		client: &http.Client{
			Timeout: eclassHTTPTimeout,
			// 会话失效时服务端 302 到统一身份认证:停在这一跳,别把登录页 HTML
			// 当成接口响应读进来。是否要重新登录由 getJSON 判定。
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// getJSON 取一个接口的 JSON。HTML/302 一律算「会话已失效」。
func (c *eclassClient) getJSON(path string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, eclassBase+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", c.cookie)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Referer", eclassBase+"/"+eclassLang+"/home")
	req.Header.Set("User-Agent", eclassUA)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("content-type")
	if isEclassAuthFailure(resp.StatusCode, ct) {
		return nil, errEclassNotLoggedIn
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

// isEclassAuthFailure 这个响应是不是「会话不可用」而不是业务错误。
// 会话失效时服务端 302 到统一身份认证;跳转没跟到底时也可能拿回登录页 HTML。
func isEclassAuthFailure(status int, contentType string) bool {
	switch status {
	case http.StatusFound, http.StatusMovedPermanently, http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect, http.StatusUnauthorized, http.StatusForbidden:
		return true
	}
	return !strings.Contains(contentType, "json")
}

// eclassUA 与系统 Edge 一致的 UA。实测不带它也照样取到数据,带着只是不让
// 这批请求在上游日志里显得突兀。
const eclassUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0"

// ---------------------------------------------------------------- 会话 cookie 存取

// eclassCookieMem 进程内缓存明文 cookie,省掉每次刷新都做一次 DPAPI 解密。
var eclassCookieMem struct {
	mu     sync.Mutex
	cookie string
	loaded bool
}

// savedEclassCookie 读取保存的乐学会话 cookie(空 = 没存过)。
func savedEclassCookie() string {
	eclassCookieMem.mu.Lock()
	defer eclassCookieMem.mu.Unlock()
	if eclassCookieMem.loaded {
		return eclassCookieMem.cookie
	}
	eclassCookieMem.loaded = true
	enc := strings.TrimSpace(currentSettings().EclassCookieEnc)
	if enc == "" {
		return ""
	}
	plain, err := unprotectSecret(enc)
	if err != nil || plain == "" {
		// 换过机器/Windows 账户就会解不开,当作没存过,下次登录成功会重存。
		logger.Printf("[乐学] 保存的会话 cookie 解不开(%v),当作未保存", err)
		return ""
	}
	eclassCookieMem.cookie = plain
	return plain
}

// storeEclassCookie 保存会话 cookie(DPAPI 加密,与密码同法)。
func storeEclassCookie(cookie string) {
	cookie = strings.TrimSpace(cookie)
	if cookie == "" {
		return
	}
	eclassCookieMem.mu.Lock()
	same := eclassCookieMem.cookie == cookie
	eclassCookieMem.cookie = cookie
	eclassCookieMem.loaded = true
	eclassCookieMem.mu.Unlock()
	if same {
		return
	}
	enc, err := protectSecret(cookie)
	if err != nil {
		logger.Printf("[乐学] 会话 cookie 加密失败,本次不保存:%v", err)
		return
	}
	s := currentSettings()
	if s.EclassCookieEnc == enc {
		return
	}
	s.EclassCookieEnc = enc
	replaceSettingsCache(s) // 先同步内存,免得设置页下次保存把它覆盖回旧值
	if err := writeSettings(s); err != nil {
		logger.Printf("[乐学] 会话 cookie 保存失败:%v", err)
		return
	}
	logger.Printf("[乐学] 已保存会话 cookie,后续刷新不再启动浏览器")
}

// forgetEclassCookie 会话确认失效时清掉保存的 cookie。
func forgetEclassCookie() {
	eclassCookieMem.mu.Lock()
	eclassCookieMem.cookie = ""
	eclassCookieMem.loaded = true
	eclassCookieMem.mu.Unlock()
	s := currentSettings()
	if s.EclassCookieEnc == "" {
		return
	}
	s.EclassCookieEnc = ""
	replaceSettingsCache(s)
	if err := writeSettings(s); err != nil {
		logger.Printf("[乐学] 清理过期会话 cookie 失败:%v", err)
		return
	}
	logger.Printf("[乐学] 会话已失效,已清理保存的 cookie")
}

// eclassCookieFromBrowser 从浏览器会话里取乐学的 session cookie。
// 这是纯 HTTP 采集的凭据来源:浏览器登录成功一次,之后不再需要它。
func eclassCookieFromBrowser(s *browserSession) (string, error) {
	host := eclassHost()
	nctx, cancel := context.WithTimeout(s.tab, actionTO)
	defer cancel()
	res, err := chromedp.Call(nctx, network.GetCookies, network.GetCookiesParams{})
	if err != nil {
		return "", fmt.Errorf("读取乐学 Cookie 失败:%w", err)
	}
	var parts []string
	for _, c := range res.Cookies {
		if c.Name != "session" || !strings.Contains(c.Domain, host) {
			continue
		}
		parts = append(parts, c.Name+"="+c.Value)
	}
	if len(parts) == 0 {
		return "", errEclassNotLoggedIn
	}
	return strings.Join(parts, "; "), nil
}

// eclassHost eclassBase 的主机名(取 cookie 时按域过滤用)。
func eclassHost() string {
	if u, err := url.Parse(eclassBase); err == nil && u.Host != "" {
		return u.Host
	}
	return "zy-cdc.bit.edu.cn"
}

// ---------------------------------------------------------------- 采集

// eclassCollected 一轮乐学采集的结果。
type eclassCollected struct {
	Items     []Item
	Courses   []Course // 来自 /api/my-courses,用于补齐课程表与深扫课程号
	Submitted map[string][]interface{}
	ViaGo     bool
}

// collectEclassHTTP 纯 HTTP 采集(不起浏览器):快路径 /api/todos,
// deep=true 时再按方案 C+ 并行扫每门课。
func collectEclassHTTP(cookie string, deep bool) (*eclassCollected, error) {
	c := newEclassClient(cookie)
	res := &eclassCollected{Submitted: map[string][]interface{}{}, ViaGo: true}
	t0 := time.Now()

	raw, err := c.getJSON("/api/todos?no-intercept=true")
	if err != nil {
		return nil, err
	}
	items, courses, err := parseTodos(raw)
	if err != nil {
		return nil, err
	}
	res.Items, res.Courses = items, courses
	// 与浏览器路径一致:快路径只有标题/截止时间,描述与提交数要补
	// (报告靠描述判「无需提交」、靠提交数判「未完成」)。
	c.enrichTodos(res.Items)
	fmt.Printf(">> 乐学待办(纯 HTTP,不开浏览器):未提交任务 %d 条\n", len(res.Items))
	if !deep {
		return res, nil
	}
	nTodo := len(res.Items)
	dt0 := time.Now()

	// 深扫:课程表从 my-courses 拿(顺带补上待办里没出现的课)
	scs, err := c.myCourses()
	if err != nil {
		return res, nil // 待办已经拿到了,深扫失败只降级,不推翻整个结果
	}
	mergeCourseTitles(&res.Courses, scs)
	items, submitted, err := c.scanAll(scs)
	if err != nil {
		logger.Printf("[乐学] 纯 HTTP 深扫未完成(%v),沿用快路径结果", err)
		return res, nil
	}
	res.Items = items
	res.Submitted = submitted
	fmt.Printf(">> 深度扫描(纯 HTTP):%d 门课 %d 条,耗时 %dms(快路径 %d 条,本轮共 %dms)\n",
		len(scs), len(items), time.Since(dt0).Milliseconds(),
		nTodo, time.Since(t0).Milliseconds())
	return res, nil
}

// enrichTodos 给快路径的待办补上描述与提交数(浏览器路径的 jsFetchTodos 做的同一件事)。
func (c *eclassClient) enrichTodos(items []Item) {
	if len(items) == 0 {
		return
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i := range items {
		wg.Add(1)
		go func(it *Item) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			raw, err := c.getJSON("/api/activities/" + idString(it.ID))
			if err != nil {
				return
			}
			var j map[string]any
			if json.Unmarshal(raw, &j) != nil {
				return
			}
			desc := ""
			if data, ok := j["data"].(map[string]any); ok {
				desc, _ = data["description"].(string)
			}
			if desc == "" {
				desc, _ = j["description"].(string)
			}
			it.Desc = desc
			if it.Kind != kindExam {
				if v, ok := j["user_submit_count"].(float64); ok {
					it.SC = int(v)
				}
			}
		}(&items[i])
	}
	wg.Wait()
}

// myCourses 取本人课程列表。
func (c *eclassClient) myCourses() ([]Course, error) {
	raw, err := c.getJSON("/api/my-courses")
	if err != nil {
		return nil, err
	}
	var payload struct {
		Courses []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"courses"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("解析课程列表失败:%w", err)
	}
	out := make([]Course, 0, len(payload.Courses))
	for _, x := range payload.Courses {
		out = append(out, Course{ZyID: idString(x.ID), Title: normalizeTitle(x.Name)})
	}
	return out, nil
}

// scanAll 方案 C+:每课 4 个端点(homework-activities / questionnaire-list /
// exams / submitted-exams),课程级 eclassHTTPWorkers 并发,不再逐条补详情。
func (c *eclassClient) scanAll(courses []Course) ([]Item, map[string][]interface{}, error) {
	var (
		mu        sync.Mutex
		items     []Item
		submitted = map[string][]interface{}{}
		firstErr  error
	)
	sem := make(chan struct{}, eclassHTTPWorkers)
	var wg sync.WaitGroup
	for _, co := range courses {
		zy := co.ZyID
		if zy == "" {
			continue
		}
		for _, ep := range []struct{ path, key string }{
			{"/api/courses/%s/homework-activities?page=1&page_size=100", "homework_activities"},
			{"/api/courses/%s/questionnaire-list?page=1&page_size=100", "questionnaires"},
			{"/api/courses/%s/exams", "exams"},
		} {
			wg.Add(1)
			go func(path, key string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				list, err := c.getList(path, key)
				if err != nil {
					noteErr(&mu, &firstErr, err)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				for _, x := range list {
					if it, ok := itemFromActivity(zy, key, x); ok {
						items = append(items, it)
					}
				}
			}(fmt.Sprintf(ep.path, zy), ep.key)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			raw, err := c.getJSON("/api/courses/" + zy + "/submitted-exams?no-intercept=true")
			if err != nil {
				noteErr(&mu, &firstErr, err)
				return
			}
			var payload struct {
				ExamIDs []any `json:"exam_ids"`
			}
			if json.Unmarshal(raw, &payload) != nil {
				return
			}
			mu.Lock()
			submitted[zy] = payload.ExamIDs
			mu.Unlock()
		}()
	}
	wg.Wait()
	if firstErr != nil && len(items) == 0 {
		return nil, nil, firstErr
	}
	return items, submitted, nil
}

func noteErr(mu *sync.Mutex, first *error, err error) {
	mu.Lock()
	if *first == nil {
		*first = err
	}
	mu.Unlock()
}

// getList 取一个「分页列表」端点并翻完全部页(最多 eclassMaxPages 页)。
func (c *eclassClient) getList(path, key string) ([]map[string]any, error) {
	var out []map[string]any
	for page := 1; page <= eclassMaxPages; page++ {
		p := path
		if strings.Contains(p, "page=1") {
			p = strings.Replace(p, "page=1", "page="+idString(page), 1)
		}
		raw, err := c.getJSON(p)
		if err != nil {
			return out, err
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			return out, fmt.Errorf("解析 %s 失败:%w", key, err)
		}
		list, _ := payload[key].([]any)
		for _, x := range list {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		pages := 1
		if v, ok := payload["pages"].(float64); ok && int(v) > 1 {
			pages = int(v)
		}
		if page >= pages {
			break
		}
	}
	return out, nil
}

// itemFromActivity 把一个活动条目换成 Item(口径与 jsCollectEclass 一致:
// 只取有截止时间的;提交状态取 user_submit_count,描述取 data.description)。
func itemFromActivity(zy, listKey string, x map[string]any) (Item, bool) {
	end, _ := x["end_time"].(string)
	if end == "" {
		return Item{}, false
	}
	kind := ""
	sc := -1
	switch listKey {
	case "homework_activities":
		kind = kindHomework
		if v, ok := x["user_submit_count"].(float64); ok {
			sc = int(v)
		}
	case "questionnaires":
		// 问卷列表没有 per-user 提交标志,继续归「未知」(与浏览器路径一致)
		kind = kindQuestionnaire
	default:
		kind = kindExam
	}
	title, _ := x["title"].(string)
	desc := ""
	if data, ok := x["data"].(map[string]any); ok {
		desc, _ = data["description"].(string)
	}
	if kind == kindExam {
		desc, _ = x["description"].(string)
	}
	return Item{Zy: zy, Kind: kind, ID: x["id"], Title: title, End: end, SC: sc, Desc: desc}, true
}

// mergeCourseTitles 用后者补齐前者缺的课程(同 zy 以已有标题为准)。
func mergeCourseTitles(dst *[]Course, more []Course) {
	have := map[string]bool{}
	for _, c := range *dst {
		have[c.ZyID] = true
	}
	for _, c := range more {
		if c.ZyID != "" && !have[c.ZyID] {
			have[c.ZyID] = true
			*dst = append(*dst, c)
		}
	}
}

// ---------------------------------------------------------------- 采集入口

// collectEclass 采集乐学的待办与(可选)深扫:
//
//   - 存了会话 cookie 且可用 -> 纯 HTTP 并发抓,**不启动浏览器**;
//   - 没有或已失效          -> 回落到浏览器会话(原来的路径),成功后再把
//     新 cookie 存下来,下一轮就不用再起浏览器了。
//
// 返回值里的 Courses 来自 /api/my-courses,调用方并进课程表即可。
func collectEclass(s *browserSession, deep bool) (*eclassCollected, error) {
	if cookie := savedEclassCookie(); cookie != "" {
		res, err := collectEclassHTTP(cookie, deep)
		if err == nil {
			return res, nil
		}
		if errors.Is(err, errEclassNotLoggedIn) {
			logger.Printf("[乐学] 保存的会话已失效,转浏览器会话")
			forgetEclassCookie()
		} else {
			logger.Printf("[乐学] 纯 HTTP 采集失败(%v),转浏览器会话", err)
		}
	}
	if s == nil {
		return nil, errNotLoggedIn
	}
	res, err := collectEclassBrowser(s, deep)
	if err != nil {
		return nil, err
	}
	// 浏览器会话可用:把 cookie 存下来,之后的刷新就不用再起浏览器
	if cookie, cerr := eclassCookieFromBrowser(s); cerr == nil {
		storeEclassCookie(cookie)
	}
	return res, nil
}

// collectEclassBrowser 浏览器会话内采集(会话失效时这里会触发 CAS 静默续期)。
func collectEclassBrowser(s *browserSession, deep bool) (*eclassCollected, error) {
	if err := s.navigate(eclassWork, 0); err != nil {
		return nil, err
	}
	var todos struct {
		OK      bool   `json:"ok"`
		Items   []Item `json:"items"`
		Courses []struct {
			ZyID  string `json:"zyId"`
			Title string `json:"title"`
		} `json:"courses"`
	}
	// 会话过期时此导航触发 CAS 静默续期(重定向链),轮询窗口要盖住它
	ready := false
	deadline := time.Now().Add(todosWaitTO)
	for time.Now().Before(deadline) {
		out, err := s.eval("(" + jsFetchTodos + ")()")
		if err == nil && json.Unmarshal([]byte(out), &todos) == nil && todos.OK {
			ready = true
			break
		}
		time.Sleep(700 * time.Millisecond)
	}
	if !ready {
		return nil, errNotLoggedIn
	}
	res := &eclassCollected{Items: todos.Items, Submitted: map[string][]interface{}{}}
	fmt.Printf(">> 乐学待办(浏览器):未提交任务 %d 条\n", len(res.Items))
	for _, c := range todos.Courses {
		if c.ZyID != "" {
			res.Courses = append(res.Courses, Course{ZyID: c.ZyID, Title: c.Title})
		}
	}
	if !deep {
		return res, nil
	}

	// 深扫的课程号来自 /api/my-courses(不再借延河课堂的课程表)
	out, err := s.eval("(" + jsFetchMyCourses + ")()")
	if err == nil {
		var mc struct {
			OK      bool `json:"ok"`
			Courses []struct {
				ZyID  string `json:"zyId"`
				Title string `json:"title"`
			} `json:"courses"`
		}
		if json.Unmarshal([]byte(out), &mc) == nil && mc.OK {
			list := make([]Course, 0, len(mc.Courses))
			for _, c := range mc.Courses {
				list = append(list, Course{ZyID: c.ZyID, Title: c.Title})
			}
			res.Courses = list
		}
	}
	var zyIDs []string
	for _, c := range res.Courses {
		if c.ZyID != "" {
			zyIDs = append(zyIDs, c.ZyID)
		}
	}
	if len(zyIDs) == 0 {
		return res, nil
	}
	dt0 := time.Now()
	zyJSON, _ := json.Marshal(zyIDs)
	out, err = s.eval("(" + jsCollectEclass + ")(" + string(zyJSON) + ")")
	if err != nil {
		return res, nil // 深扫失败只降级:快路径的结果照样可用
	}
	var ec struct {
		Items          []Item                   `json:"items"`
		SubmittedExams map[string][]interface{} `json:"submittedExams"`
	}
	if json.Unmarshal([]byte(out), &ec) != nil {
		return res, nil
	}
	if ec.Items != nil {
		res.Items = ec.Items
	}
	if ec.SubmittedExams != nil {
		res.Submitted = ec.SubmittedExams
	}
	fmt.Printf(">> 深度扫描(浏览器):%d 门课 %d 条,耗时 %dms\n",
		len(zyIDs), len(res.Items), time.Since(dt0).Milliseconds())
	return res, nil
}

// parseTodos 解析 /api/todos 的响应。课程名/课号由待办自带,不用另外关联。
func parseTodos(raw []byte) ([]Item, []Course, error) {
	var payload struct {
		List []struct {
			CourseID   int    `json:"course_id"`
			CourseName string `json:"course_name"`
			Kind       string `json:"type"`
			ID         any    `json:"id"`
			Title      string `json:"title"`
			End        string `json:"end_time"`
		} `json:"todo_list"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, fmt.Errorf("解析待办失败:%w", err)
	}
	var (
		items   []Item
		courses []Course
		seen    = map[string]bool{}
	)
	for _, t := range payload.List {
		zy := idString(t.CourseID)
		if zy == "" || zy == "0" {
			continue
		}
		items = append(items, Item{Zy: zy, Kind: t.Kind, ID: t.ID, Title: t.Title, End: t.End, SC: -1})
		if t.CourseName != "" && !seen[zy] {
			seen[zy] = true
			courses = append(courses, Course{ZyID: zy, Title: t.CourseName})
		}
	}
	return items, courses, nil
}
