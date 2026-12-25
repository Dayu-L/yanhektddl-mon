package main

// 乐学端点抓取成本对比(调查脚本,默认不跑)。
//
// 结论与数据见 docs/zy-cdc-api.md:zy-cdc 与 zy-eclass 是同一后端,响应逐字节相同;
// 深扫换成 homework-activities / questionnaire-list / exams / submitted-exams 后,
// 请求数 86 -> 61、字节 751 KB -> 275 KB,且不再有逐条详情。
//
// 用法:
//   1) 先人工登录一次(可见窗口,复用程序自己的 browser_profile):
//        $env:CDC_PROBE="1"; go test -run TestEclassProbeLogin -v .
//   2) 两个域名各跑一遍计划对比:
//        $env:CDC_PROBE="1"; go test -run TestEclassProbePlans -v .
//
// 之所以要人工登录:统一身份认证页需要输入账号密码(或扫码/短信),脚本不碰凭据。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const cdcHome = "https://zy-cdc.bit.edu.cn/"

func probeSkip(t *testing.T) bool {
	if os.Getenv("CDC_PROBE") == "" {
		t.Skip("set CDC_PROBE=1 to run")
	}
	return false
}

// TestEclassProbeLogin 打开可见浏览器,等人工完成一次统一身份认证。
func TestEclassProbeLogin(t *testing.T) {
	if probeSkip(t) {
		return
	}
	isolateRuntimeAt(t, filepath.Join("build", "tmp", "cdc-probe"))
	s, err := openBrowser(true)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.close()
	if err := s.navigate(cdcHome, time.Second); err != nil {
		t.Logf("navigate: %v", err)
	}
	fmt.Println(">>> 请在窗口内完成统一身份认证(最多等 8 分钟)<<<")
	deadline := time.Now().Add(8 * time.Minute)
	for time.Now().Before(deadline) {
		out, err := s.eval(`(async () => {
		  const r = await fetch('/api/todos?no-intercept=true', {credentials: 'include'});
		  if (r.status !== 200) return JSON.stringify({ok: false});
		  const j = await r.json();
		  return JSON.stringify({ok: Array.isArray(j.todo_list)});
		})()`)
		if err == nil && out == `{"ok":true}` {
			fmt.Println(">>> 登录成功")
			return
		}
		time.Sleep(3 * time.Second)
	}
	t.Fatal("等待登录超时")
}

// TestEclassProbePlans 同一套课程数据上对比两种深扫计划。
func TestEclassProbePlans(t *testing.T) {
	if probeSkip(t) {
		return
	}
	isolateRuntimeAt(t, filepath.Join("build", "tmp", "cdc-probe"))
	s, err := openBrowser(false)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.close()

	for _, host := range []struct{ name, home string }{
		{"cdc", cdcHome}, {"eclass", eclassHome},
	} {
		if err := s.navigate(host.home, 800*time.Millisecond); err != nil {
			t.Logf("navigate: %v", err)
		}
		for _, plan := range []string{"B(现网深扫)", "C+(推荐)"} {
			js := probePlanB
			if plan == "C+(推荐)" {
				js = probePlanC
			}
			out, err := s.eval(js)
			if err != nil {
				t.Errorf("%s %s: %v", host.name, plan, err)
				continue
			}
			var v map[string]any
			if json.Unmarshal([]byte(out), &v) != nil {
				t.Errorf("%s %s: %s", host.name, plan, out)
				continue
			}
			fmt.Printf("%-7s %-12s req=%-4v bytes=%-8v wall=%-6vms items=%v\n",
				host.name, plan, v["req"], v["bytes"], v["wallMs"], v["items"])
		}
	}
}

// probeScanCore 两个计划共用:请求计数 + 课程列表 + 课程级 6 并发。
const probeScanCore = `
  const stat = {req: 0, bytes: 0};
  const get = async (u) => {
    stat.req++;
    try {
      const r = await fetch(u, {credentials: 'include'});
      const ct = r.headers.get('content-type') || '';
      const t = await r.text();
      stat.bytes += t.length;
      if (r.status !== 200 || ct.indexOf('json') < 0) return null;
      return JSON.parse(t);
    } catch (e) { return null; }
  };
  const t0 = performance.now();
  const cl = await get('/api/my-courses');
  const ids = ((cl && cl.courses) || []).map(c => c.id);
  let items = 0;
`

// probePlanB 现网深扫(jsCollectEclass 的做法):每课 activities + exams + submitted-exams,
// 再逐条补活动详情(全局 12 并发)。
const probePlanB = `(async () => {` + probeScanCore + `
  let detActive = 0; const detQueue = [];
  const pump = () => {
    while (detActive < 12 && detQueue.length) {
      const job = detQueue.shift(); detActive++;
      get('/api/activities/' + job.id).then(() => { detActive--; pump(); });
    }
  };
  const scanCourse = async (id) => {
    const [a, e] = await Promise.all([
      get('/api/courses/' + id + '/activities?sub_course_id=0'),
      get('/api/courses/' + id + '/exams'),
      get('/api/courses/' + id + '/submitted-exams?no-intercept=true')]);
    const details = [];
    if (a && a.activities) for (const x of a.activities) {
      if ((x.type === 'homework' || x.type === 'questionnaire') && x.end_time) { items++; details.push(x.id); }
    }
    if (e && e.exams) for (const x of e.exams) if (x.end_time) items++;
    for (const d of details) detQueue.push({id: d});
    pump();
    while (detQueue.length || detActive) await new Promise(r => setTimeout(r, 20));
  };
  let idx = 0; const workers = [];
  for (let k = 0; k < 6 && k < ids.length; k++) workers.push((async () => {
    while (true) { const i = idx++; if (i >= ids.length) return; await scanCourse(ids[i]); }
  })());
  await Promise.all(workers);
  return JSON.stringify({req: stat.req, bytes: stat.bytes, items: items,
    wallMs: Math.round(performance.now() - t0)});
})()`

// probePlanC 推荐方案:每课 homework-activities + questionnaire-list + exams
// + submitted-exams,提交状态与描述都在列表里,不再补详情。
const probePlanC = `(async () => {` + probeScanCore + `
  const scanCourse = async (id) => {
    const [h, q, e] = await Promise.all([
      get('/api/courses/' + id + '/homework-activities?page=1&page_size=100'),
      get('/api/courses/' + id + '/questionnaire-list?page=1&page_size=100'),
      get('/api/courses/' + id + '/exams'),
      get('/api/courses/' + id + '/submitted-exams?no-intercept=true')]);
    if (h) for (const x of (h.homework_activities || [])) if (x.end_time) items++;
    if (q) for (const x of (q.questionnaires || [])) if (x.end_time) items++;
    if (e) for (const x of (e.exams || [])) if (x.end_time) items++;
  };
  let idx = 0; const workers = [];
  for (let k = 0; k < 6 && k < ids.length; k++) workers.push((async () => {
    while (true) { const i = idx++; if (i >= ids.length) return; await scanCourse(ids[i]); }
  })());
  await Promise.all(workers);
  return JSON.stringify({req: stat.req, bytes: stat.bytes, items: items,
    wallMs: Math.round(performance.now() - t0)});
})()`
