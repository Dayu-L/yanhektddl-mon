package main

// 延河课堂(aite)的纯 HTTP 采集。
//
// 它是个 Laravel 应用:课程接口是普通 JSON GET,凭据只有 PHPSESSID 一个
// (外加 _csrf),请求头用 x-requested-with / accept-content-type 标明是 XHR
// ——与浏览器里 jsFetchCourses 发的一模一样。所以只要有 cookie 就能脱离浏览器。
//
// 注意:延河的**登录**要图形验证码,纯 HTTP 复刻不了;cookie 失效后仍由
// 浏览器(登录向导/半自动登录)接手,成功后 captureCookiesFromBrowser 存回来。

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// aitaClient 带共享 cookie 罐的延河课堂请求。
type aitaClient struct {
	client *http.Client
}

func newAitaClient() *aitaClient {
	return &aitaClient{client: newSessionClient()}
}

// fetchCourses 取本人课程列表(含课程关闭时间 EndAt)。
// 返回 errNotLoggedIn 表示会话失效;其它错误是网络/解析问题。
func (c *aitaClient) fetchCourses() ([]Course, error) {
	req, err := http.NewRequest(http.MethodGet, courseAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("accept-content-type", "application/json")
	req.Header.Set("x-requested-with", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", portalURL)
	req.Header.Set("User-Agent", eclassUA)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		(resp.StatusCode >= 300 && resp.StatusCode < 400) {
		return nil, errNotLoggedIn
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Params struct {
			Result struct {
				Total int `json:"total"`
				Data  []struct {
					ID       int64  `json:"Id"`
					Title    string `json:"Title"`
					Teacher  string `json:"Teacher"`
					KkxyName string `json:"KkxyName"`
					Zhiyuan  any    `json:"zhiyuan_id"`
					EndAt    int64  `json:"EndAt"`
					TermName string `json:"TermName"`
				} `json:"data"`
			} `json:"result"`
		} `json:"params"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("解析课程列表失败:%w", err)
	}
	res := payload.Params.Result
	if res.Total == 0 && len(res.Data) == 0 {
		return nil, errNotLoggedIn // 接口放行但没数据:多半是被登录页兜住了
	}
	courses := make([]Course, 0, len(res.Data))
	for _, x := range res.Data {
		zy := ""
		if x.Zhiyuan != nil {
			zy = idString(x.Zhiyuan)
		}
		courses = append(courses, Course{
			ID: x.ID, Platform: platformAita, ZyID: zy,
			Title: normalizeTitle(x.Title), Teacher: x.Teacher,
			College: x.KkxyName, EndAt: x.EndAt, Term: x.TermName,
		})
	}
	saveSessionCookies()
	return courses, nil
}

// collectAitaHTTP 纯 HTTP 取延河课堂课程(不起浏览器)。
func collectAitaHTTP() ([]Course, error) {
	if len(sessionCookies().snapshot()) == 0 {
		return nil, errNotLoggedIn
	}
	return newAitaClient().fetchCourses()
}

// collectAita 采集延河课堂课程列表:先纯 HTTP,失败再回落到浏览器会话。
// 浏览器成功后把 cookie 收进共享罐(含统一身份认证那几层),下次就不起了。
func collectAita(s *browserSession) ([]Course, bool) {
	if len(sessionCookies().snapshot()) > 0 {
		courses, err := collectAitaHTTP()
		if err == nil {
			return courses, true
		}
		if errors.Is(err, errNotLoggedIn) {
			logger.Printf("[延河] 纯 HTTP 采集:会话已失效,转浏览器")
		} else {
			logger.Printf("[延河] 纯 HTTP 采集失败(%v),转浏览器", err)
		}
	}
	if s == nil {
		return nil, false
	}
	courses, ok := fetchAitaCourses(s)
	if ok {
		if err := captureCookiesFromBrowser(s); err != nil {
			logger.Printf("[延河] 保存浏览器会话失败:%v", err)
		}
	}
	return courses, ok
}
