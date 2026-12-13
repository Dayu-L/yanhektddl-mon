package main

// 乐学的纯 HTTP 采集:整轮扫描都不必开浏览器。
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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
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

// eclassClient 一组带会话的乐学请求。凭据来自共享 cookie 罐
// (session_jar.go),不带的话就是未登录。
type eclassClient struct {
	client *http.Client
	jar    *sessionJar
}

func newEclassClient() *eclassClient {
	return &eclassClient{client: newSessionClient(), jar: sessionCookies()}
}

// getJSON 取一个接口的 JSON。
// 跟随重定向:会话过期时服务端会把人送去统一身份认证,拿到 ticket 后再送回来
// —— 那条链走完(罐里有 CAS/Keycloak 凭据时)就是一次静默续期。
// 最后落在登录页 HTML 上,才算「会话失效」。
func (c *eclassClient) getJSON(path string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, eclassBase+path, nil)
	if err != nil {
		return nil, err
	}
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
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	saveSessionCookies() // 续期拿回来的新 cookie 落盘
	return b, nil
}

// isEclassAuthFailure 这个响应是不是「会话不可用」而不是业务错误。
// 会话失效时服务端 302 去统一身份认证;跟完重定向也可能拿回登录页 HTML。
func isEclassAuthFailure(status int, contentType string) bool {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return true
	case status >= 300 && status < 400:
		return true // 重定向没跟完(环路/跳太多)
	case status == http.StatusOK:
		return !strings.Contains(contentType, "json")
	}
	return false
}

// eclassUA 与系统 Edge 一致的 UA。实测不带它也照样取到数据,带着只是不让
// 这批请求在上游日志里显得突兀。
const eclassUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0"

// ---------------------------------------------------------------- 采集

// eclassCollected 一轮乐学采集的结果。
type eclassCollected struct {
	Items     []Item
	Courses   []Course // 来自 /api/my-courses:课程表与逐课扫描的课程号
	Submitted map[string][]interface{}
	ViaGo     bool
}

// collectEclassHTTP 纯 HTTP 采集(不起浏览器):课程表 + 每门课的作业/考试/问卷。
// 全量扫描是唯一模式:课程表与任务一次拿全。
func collectEclassHTTP() (*eclassCollected, error) {
	c := newEclassClient()
	res := &eclassCollected{Submitted: map[string][]interface{}{}, ViaGo: true}
	t0 := time.Now()

	courses, err := c.myCourses()
	if err != nil {
		return nil, err
	}
	items, submitted, err := c.scanAll(courses)
	if err != nil {
		return nil, err
	}
	res.Courses = courses
	res.Items = items
	res.Submitted = submitted
	fmt.Printf(">> 乐学(纯 HTTP,不开浏览器):%d 门课 %d 条,耗时 %dms\n",
		len(courses), len(items), time.Since(t0).Milliseconds())
	return res, nil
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

// collectEclass 采集乐学的一整轮数据(逐门课扫作业/考试/问卷):
//
//   - cookie 罐里有可用的乐学会话 -> 纯 HTTP 并发抓,**不启动浏览器**;
//   - 没有或已失效(且 CAS/Keycloak 那层也救不回来) -> 回落到浏览器会话
//     (原来的路径),成功后把 cookie 收进罐里,下一轮就不用再起浏览器了。
//
// 返回值里的 Courses 来自 /api/my-courses,调用方并进课程表即可。
func collectEclass(s *browserSession) (*eclassCollected, error) {
	if len(sessionCookies().snapshot()) > 0 {
		res, err := collectEclassHTTP()
		if err == nil {
			return res, nil
		}
		if errors.Is(err, errEclassNotLoggedIn) {
			logger.Printf("[乐学] 纯 HTTP 采集:会话已失效(重定向链上也没拿到票),转浏览器会话")
		} else {
			logger.Printf("[乐学] 纯 HTTP 采集失败(%v),转浏览器会话", err)
		}
	}
	if s == nil {
		return nil, errNotLoggedIn
	}
	res, err := collectEclassBrowser(s)
	if err != nil {
		return nil, err
	}
	// 浏览器会话可用:把 cookie 收进罐里,之后的刷新就不用再起浏览器
	if cerr := captureCookiesFromBrowser(s); cerr != nil {
		logger.Printf("[乐学] 保存浏览器会话失败:%v", cerr)
	}
	return res, nil
}

// collectEclassBrowser 浏览器会话内采集(会话失效时这里会触发 CAS 静默续期)。
// 与纯 HTTP 路径同口径:课程号取 /api/my-courses,不再借延河课堂的课程表。
func collectEclassBrowser(s *browserSession) (*eclassCollected, error) {
	if err := s.navigate(eclassWork, 0); err != nil {
		return nil, err
	}
	// 会话过期时这次导航会触发 CAS 静默续期(重定向链),轮询窗口要盖住它
	var mc struct {
		OK      bool `json:"ok"`
		Courses []struct {
			ZyID  string `json:"zyId"`
			Title string `json:"title"`
		} `json:"courses"`
	}
	ready := false
	deadline := time.Now().Add(todosWaitTO)
	for time.Now().Before(deadline) {
		out, err := s.eval("(" + jsFetchMyCourses + ")()")
		if err == nil && json.Unmarshal([]byte(out), &mc) == nil && mc.OK {
			ready = true
			break
		}
		time.Sleep(700 * time.Millisecond)
	}
	if !ready {
		return nil, errNotLoggedIn
	}
	res := &eclassCollected{Submitted: map[string][]interface{}{}}
	var zyIDs []string
	for _, c := range mc.Courses {
		if c.ZyID != "" {
			res.Courses = append(res.Courses, Course{ZyID: c.ZyID, Title: c.Title})
			zyIDs = append(zyIDs, c.ZyID)
		}
	}
	if len(zyIDs) == 0 {
		return res, nil
	}
	t0 := time.Now()
	zyJSON, _ := json.Marshal(zyIDs)
	out, err := s.eval("(" + jsCollectEclass + ")(" + string(zyJSON) + ")")
	if err != nil {
		return nil, err
	}
	var ec struct {
		Items          []Item                   `json:"items"`
		SubmittedExams map[string][]interface{} `json:"submittedExams"`
	}
	if err := json.Unmarshal([]byte(out), &ec); err != nil {
		return nil, err
	}
	res.Items = ec.Items
	if ec.SubmittedExams != nil {
		res.Submitted = ec.SubmittedExams
	}
	fmt.Printf(">> 乐学(浏览器):%d 门课 %d 条,耗时 %dms\n",
		len(zyIDs), len(res.Items), time.Since(t0).Milliseconds())
	return res, nil
}
