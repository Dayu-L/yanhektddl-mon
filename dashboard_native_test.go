package main

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/golden"
)

var dashTestNow = time.Date(2026, 12, 18, 12, 0, 0, 0, TZ)

func mkDashRow(key, title, plat, kind, course string, end time.Time, descHTML string) dashRow {
	return dashRow{
		Key: key, Title: title, Platform: plat, Kind: kind, Course: course,
		End: end.Format(time.RFC3339), URL: "https://example.com/" + key,
		DescMD: htmlToMarkdown(descHTML),
	}
}

func sampleDashVM() dashVM {
	rows := func(prefix string, n int) []dashRow {
		out := make([]dashRow, 0, n)
		for i := 1; i <= n; i++ {
			out = append(out, mkDashRow(
				fmt.Sprintf("%s%d", prefix, i), fmt.Sprintf("%s任务%d", prefix, i),
				"乐学", "作业", "课程A", dashTestNow.Add(time.Duration(10+i)*24*time.Hour), ""))
		}
		return out
	}
	vm := dashVM{
		OK:        true,
		FetchedAt: dashTestNow.Format(time.RFC3339),
		Missed: []dashRow{
			mkDashRow("m1", "过期作业", "乐学", "作业", "课程A", dashTestNow.Add(-time.Hour), "<p>已经过期了</p>"),
		},
		Urgent: []dashRow{
			mkDashRow("u1", "紧急作业", "乐学", "作业", "课程A", dashTestNow.Add(2*time.Hour+30*time.Second), "<p>要求:完成实验一</p>"),
			mkDashRow("u2", "话题讨论A", "智慧树", "话题讨论", "课程B", dashTestNow.Add(24*time.Hour), ""),
		},
		Week: []dashRow{
			mkDashRow("w1", "周测", "乐学", "考试/测验", "课程A", dashTestNow.Add(5*24*time.Hour), ""),
		},
		Later: rows("l", 7),
		Unknown: []dashRow{
			mkDashRow("uk1", "未知状态任务", "乐学", "作业", "课程A", dashTestNow.Add(3*24*time.Hour), ""),
		},
		Done: []dashRow{
			mkDashRow("d1", "已完成作业", "乐学", "作业", "课程A", dashTestNow.Add(-2*24*time.Hour), ""),
		},
		Ignored: []dashRow{
			mkDashRow("i1", "忽略的作业", "乐学", "作业", "课程A", dashTestNow.Add(2*24*time.Hour), ""),
			func() dashRow {
				r := mkDashRow("i2", "自动忽略的作业", "乐学", "作业", "课程A", dashTestNow.Add(-5*24*time.Hour), "")
				r.Auto = true
				return r
			}(),
		},
	}
	vm.ItemCnt = len(dashAllRows(vm))
	vm.CourseCnt = 2
	return vm
}

type dashIgnoreCall struct {
	key     string
	ignored bool
}

type fakeDash struct {
	mu sync.Mutex

	vm            dashVM
	loginRequired bool
	zhsIssue      string
	refreshing    bool
	autoText      string

	refreshStartCalls int
	ignoreCalls       []dashIgnoreCall
	openedURLs        []string
	settingsCalls     int
	loginCalls        int
	loginFromBanner   bool
	zhsLoginCalls     int
	zhsLoginErr       error

	// 忽略操作后如何改 vm:默认把行挪到 Ignored / 挪回去
	applyIgnore func(vm *dashVM, key string, ignored bool)
}

func newFakeDash() *fakeDash {
	return &fakeDash{vm: sampleDashVM(), autoText: "每天 09:00 自动巡检"}
}

func (f *fakeDash) backend() *dashBackend {
	return &dashBackend{
		Load: func() dashVM {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.vm
		},
		RefreshStart: func() error {
			f.mu.Lock()
			f.refreshStartCalls++
			f.refreshing = true
			f.mu.Unlock()
			return nil
		},
		RefreshStatus: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.refreshing
		},
		LoginRequired: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.loginRequired
		},
		ZhsLoginIssue: func() string {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.zhsIssue
		},
		LoginZhs: func() error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.zhsLoginCalls++
			return f.zhsLoginErr
		},
		Ignore: func(key string, ignored bool) error {
			f.mu.Lock()
			f.ignoreCalls = append(f.ignoreCalls, dashIgnoreCall{key, ignored})
			if f.applyIgnore != nil {
				f.applyIgnore(&f.vm, key, ignored)
			}
			f.mu.Unlock()
			return nil
		},
		OpenURL: func(u string) {
			f.mu.Lock()
			f.openedURLs = append(f.openedURLs, u)
			f.mu.Unlock()
		},
		OpenSettings: func() {
			f.mu.Lock()
			f.settingsCalls++
			f.mu.Unlock()
		},
		OpenLogin: func(fromBanner bool) {
			f.mu.Lock()
			f.loginCalls++
			f.loginFromBanner = fromBanner
			f.mu.Unlock()
		},
		AutoCheckText: func() string { return f.autoText },
	}
}

func newDashTester(t *testing.T, f *fakeDash) *ui.Tester {
	t.Helper()
	// 画布开高一点:点击/文本断言不依赖滚动位置(滚动物理另在真机回归)
	tt := ui.NewTesterWith(func() { dashboardNativeView(f.backend()) }, 1180, 3200, ui.TesterOptions{Now: dashTestNow})
	t.Cleanup(tt.Close)
	return tt
}

func waitForDash(t *testing.T, tt *ui.Tester, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

func mustClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("Click(%q): %v\ntexts=%v", label, err, tt.Texts())
	}
	tt.Frame()
}

func TestDashNativeRenders(t *testing.T) {
	f := newFakeDash()
	tt := newDashTester(t, f)

	for _, want := range []string{
		"延河课堂 DDL", "数据截至 12-18 12:00", "设置", "刷新数据",
		// 筛选胶囊(计数口径:来源看「当前类型」,类型看「当前来源」)
		"来源", "全部 15", "乐学 14", "智慧树 1",
		"类型", "作业 13", "话题讨论 1", "考试/测验 1",
		// hero:最近一项(紧急作业,还剩 2 时 0 分)
		"02:00:", "紧急作业", "另有 1 项也在 3 天内截止,见下方列表", "去完成",
		// 分组
		"已过期未提交", "3 天内截止 2 项", "7 天内截止 1 项", "更远期任务 7 项",
		"提交状态未知", "已忽略 2 项", "已完成 1 项",
		// 行内容
		"过期作业", "剩 2时0分", "剩 1天0时", "话题讨论A", "周测", "已完成作业", "忽略的作业",
		"课程A", "课程A · 作业",
		// 页脚
		"乐学 × 智慧树 · 数据来自平台官方接口 · 每天 09:00 自动巡检,也可随时手动刷新",
	} {
		if !tt.HasText(want) {
			t.Errorf("缺少文本 %q;texts=%v", want, tt.Texts())
		}
	}
	// 更远期任务默认只显示 6 条(7 条里的 l7 不显示)
	if tt.HasText("l任务7") {
		t.Errorf("更远期任务默认应只显示前 6 条")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("存在未跟踪的响应式读取:%v", u)
	}
}

func TestDashNativeFilterKindAndClear(t *testing.T) {
	f := newFakeDash()
	tt := newDashTester(t, f)

	// 类型多选:点「话题讨论 1」→ 只剩智慧树那 1 条
	mustClick(t, tt, "话题讨论 1")
	tt.Advance(60 * time.Millisecond)
	if !tt.HasText("3 天内截止 1 项") {
		t.Errorf("话题讨论筛选后应只剩 1 项;texts=%v", tt.Texts())
	}
	if tt.HasText("已过期未提交") {
		t.Errorf("已过期未提交里没有话题讨论,应隐藏")
	}
	if !tt.HasText("1天 00:0") {
		t.Errorf("hero 应换成话题讨论A(还剩 24 小时);texts=%v", tt.Texts())
	}
	// 来源计数跟着类型选择变:全部 1 / 乐学 0 / 智慧树 1
	for _, want := range []string{"全部 1", "乐学 0", "智慧树 1"} {
		if !tt.HasText(want) {
			t.Errorf("筛选后来源计数应含 %q;texts=%v", want, tt.Texts())
		}
	}
	// 多选可叠加:再点「作业 13」→ 话题讨论 + 作业共 14 条
	mustClick(t, tt, "作业 13")
	tt.Advance(20 * time.Millisecond)
	if !tt.HasText("全部 14") {
		t.Errorf("作业+话题讨论叠加后来源「全部」应为 14;texts=%v", tt.Texts())
	}
	// 再点一次「作业 13」= 取消该类型,只剩话题讨论 1 条
	mustClick(t, tt, "作业 13")
	tt.Advance(20 * time.Millisecond)
	if !tt.HasText("全部 1") {
		t.Errorf("取消作业后应只剩话题讨论;texts=%v", tt.Texts())
	}
	// 清除筛选后恢复全量
	mustClick(t, tt, "清除筛选")
	tt.Advance(20 * time.Millisecond)
	if !tt.HasText("3 天内截止 2 项") || !tt.HasText("已过期未提交") {
		t.Errorf("清除筛选后应恢复全量;texts=%v", tt.Texts())
	}
}

func TestDashNativeFilterPlatAndEmptyState(t *testing.T) {
	f := newFakeDash()
	tt := newDashTester(t, f)

	// 来源单选:只看乐学
	mustClick(t, tt, "乐学 14")
	tt.Advance(20 * time.Millisecond)
	if !tt.HasText("3 天内截止 1 项") {
		t.Errorf("只看乐学时应剩 1 条紧急(话题讨论A 是智慧树的);texts=%v", tt.Texts())
	}
	// 再点已选中的「乐学」= 取消,回到全部
	mustClick(t, tt, "乐学 14")
	tt.Advance(20 * time.Millisecond)
	if !tt.HasText("3 天内截止 2 项") {
		t.Errorf("再点一次应取消来源筛选;texts=%v", tt.Texts())
	}

	// 乐学 + 话题讨论 = 空:显示筛选空态与条件说明
	mustClick(t, tt, "乐学 14")
	tt.Advance(20 * time.Millisecond)
	mustClick(t, tt, "话题讨论 0")
	tt.Advance(20 * time.Millisecond)
	if !tt.HasText("当前筛选下没有任务") {
		t.Errorf("筛选为空时应给空态;texts=%v", tt.Texts())
	}
	if !tt.HasText("筛选条件:乐学 · 话题讨论。") {
		t.Errorf("空态应说明筛选条件;texts=%v", tt.Texts())
	}
	mustClick(t, tt, "清除筛选")
	tt.Advance(20 * time.Millisecond)
	if tt.HasText("当前筛选下没有任务") {
		t.Errorf("清除筛选后不该还是空态")
	}
}

func TestDashNativeDetailToggle(t *testing.T) {
	f := newFakeDash()
	tt := newDashTester(t, f)

	// 第一条「任务说明」(chevron 图标按钮)属于已过期的 m1(分组顺序 missed 在前)
	if tt.HasText("已经过期了") {
		t.Fatal("详情默认应折叠")
	}
	mustClick(t, tt, "任务说明")
	if !tt.HasText("已经过期了") {
		t.Errorf("点任务说明应展开作业要求(markdown 渲染);texts=%v", tt.Texts())
	}
	// 再点折叠(图标在 chevD/chevU 之间切换,无障碍名不变)
	mustClick(t, tt, "任务说明")
	if tt.HasText("已经过期了") {
		t.Errorf("再点应折叠")
	}
}

func TestDashNativeIgnoreAndRestore(t *testing.T) {
	f := newFakeDash()
	f.applyIgnore = func(vm *dashVM, key string, ignored bool) {
		// 简化模拟:忽略 → 从 Urgent 挪到 Ignored;恢复不在本用例模拟
		if !ignored {
			return
		}
		keep := vm.Urgent[:0]
		for _, r := range vm.Urgent {
			if r.Key == key {
				vm.Ignored = append(vm.Ignored, r)
				continue
			}
			keep = append(keep, r)
		}
		vm.Urgent = keep
	}
	tt := newDashTester(t, f)

	// 先筛到只剩「话题讨论」那 1 条,再点「忽略」(否则页面上会有一排同名按钮)
	mustClick(t, tt, "话题讨论 1")
	tt.Advance(20 * time.Millisecond)
	mustClick(t, tt, "忽略此任务")
	waitForDash(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.ignoreCalls) == 1
	})
	f.mu.Lock()
	got := f.ignoreCalls[0]
	f.mu.Unlock()
	if got.key != "u2" || !got.ignored {
		t.Errorf("应忽略 u2(话题讨论A),得到 %+v", got)
	}
	// 忽略后数据重载:当前筛选(话题讨论)下 u2 从「3 天内截止」挪到「已忽略」(1 项)
	waitForDash(t, tt, func() bool { return tt.HasText("已忽略 1 项") })
	if tt.HasText("3 天内截止") {
		t.Errorf("话题讨论下 u2 被忽略后,3 天内截止应隐藏;texts=%v", tt.Texts())
	}

	// 回到全部:已忽略里第一条「恢复」属于 i1(自动忽略的 i2 不给按钮)
	mustClick(t, tt, "清除筛选")
	tt.Advance(20 * time.Millisecond)
	if !tt.HasText("已忽略 3 项") {
		t.Errorf("清除筛选后已忽略应有 3 项;texts=%v", tt.Texts())
	}
	mustClick(t, tt, "取消忽略")
	waitForDash(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.ignoreCalls) == 2
	})
	f.mu.Lock()
	got = f.ignoreCalls[1]
	f.mu.Unlock()
	if got.key != "i1" || got.ignored {
		t.Errorf("恢复应针对 i1(自动忽略的行没有恢复按钮),得到 %+v", got)
	}
}

func TestDashNativeExpandMore(t *testing.T) {
	f := newFakeDash()
	tt := newDashTester(t, f)

	if tt.HasText("l任务7") {
		t.Fatal("默认应只显示 6 条远期任务")
	}
	mustClick(t, tt, "展开全部")
	if !tt.HasText("l任务7") {
		t.Errorf("展开全部后应显示第 7 条;texts=%v", tt.Texts())
	}
	if tt.HasText("展开全部") {
		t.Errorf("展开后不该还有「展开全部」")
	}
}

func TestDashNativeRefresh(t *testing.T) {
	f := newFakeDash()
	tt := newDashTester(t, f)

	mustClick(t, tt, "刷新数据")
	if !tt.HasText("抓取中…") {
		t.Errorf("刷新中按钮/时间戳应显示抓取中;texts=%v", tt.Texts())
	}
	f.mu.Lock()
	startCalls := f.refreshStartCalls
	f.mu.Unlock()
	if startCalls != 1 {
		t.Fatalf("应启动一次刷新,得到 %d", startCalls)
	}

	// 后端还在跑:轮询继续
	tt.Advance(900 * time.Millisecond)
	if !tt.HasText("抓取中…") {
		t.Errorf("后端还在跑时应继续显示抓取中")
	}

	// 刷新完成:换成新数据(多出一条紧急任务)
	f.mu.Lock()
	f.refreshing = false
	f.vm.Urgent = append(f.vm.Urgent, mkDashRow("u3", "刷新后新任务", "乐学", "作业", "课程A", dashTestNow.Add(90*time.Minute), ""))
	f.mu.Unlock()
	tt.Advance(900 * time.Millisecond)
	tt.Frame()
	waitForDash(t, tt, func() bool { return tt.HasText("刷新后新任务") })
	if tt.HasText("抓取中…") {
		t.Errorf("刷新结束后不该还显示抓取中")
	}
	// 新任务更早,hero 应换它(1 时 30 分 → 01:2x:xx)
	if !tt.HasText("01:2") {
		t.Errorf("hero 应换成刷新后的更早任务;texts=%v", tt.Texts())
	}
}

func TestDashNativeLoginBannerAndSettings(t *testing.T) {
	f := newFakeDash()
	f.loginRequired = true
	tt := newDashTester(t, f)

	if !tt.HasText("登录状态已失效,新数据抓不下来了(本机已存数据不受影响)。") {
		t.Errorf("login_required 时应显示横幅;texts=%v", tt.Texts())
	}
	mustClick(t, tt, "重新登录 →")
	waitForDash(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.loginCalls == 1
	})
	f.mu.Lock()
	fromBanner := f.loginFromBanner
	f.mu.Unlock()
	if !fromBanner {
		t.Error("横幅进来的登录应带 fromBanner=true")
	}

	mustClick(t, tt, "设置")
	waitForDash(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.settingsCalls == 1
	})
}

func TestDashNativeZhsLoginNoticeQuickEntry(t *testing.T) {
	f := newFakeDash()
	f.zhsIssue = "智慧树未登录(会话罐探测)"
	tt := newDashTester(t, f)

	if !tt.HasText("智慧树登录已失效,共享课与智慧课程暂时抓不到(乐学数据不受影响)。") {
		t.Errorf("智慧树登录失效时应显示通知栏;texts=%v", tt.Texts())
	}
	if !tt.HasText("智慧树未登录(会话罐探测)") {
		t.Errorf("通知栏应显示失效原因;texts=%v", tt.Texts())
	}
	mustClick(t, tt, "登录智慧树 →")
	waitForDash(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.zhsLoginCalls == 1
	})

	// 没有问题时通知栏不出现
	f.mu.Lock()
	f.zhsIssue = ""
	f.mu.Unlock()
	reloadDashboard()
	waitForDash(t, tt, func() bool {
		return !tt.HasText("智慧树登录已失效,共享课与智慧课程暂时抓不到(乐学数据不受影响)。")
	})
}

func TestDashNativeZhsLoginErrorShown(t *testing.T) {
	f := newFakeDash()
	f.zhsIssue = "未登录或会话已失效"
	f.zhsLoginErr = fmt.Errorf("正在抓取数据或登录中,等它结束再试")
	tt := newDashTester(t, f)

	mustClick(t, tt, "登录智慧树 →")
	waitForDash(t, tt, func() bool {
		return tt.HasText("无法启动智慧树登录:正在抓取数据或登录中,等它结束再试")
	})
}

func TestDashNativeOpenURLAndHeroGo(t *testing.T) {
	f := newFakeDash()
	tt := newDashTester(t, f)

	mustClick(t, tt, "去完成")
	waitForDash(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.openedURLs) == 1
	})
	f.mu.Lock()
	got := f.openedURLs[0]
	f.mu.Unlock()
	if got != "https://example.com/u1" {
		t.Errorf("去完成应打开 hero 的 URL,得到 %q", got)
	}
	// hero 标题链接也走同一入口
	mustClick(t, tt, "紧急作业")
	waitForDash(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.openedURLs) == 2
	})
}

func TestDashNativeEmptyStates(t *testing.T) {
	// 没有快照:无法加载数据
	f := newFakeDash()
	f.vm = dashVM{}
	tt := newDashTester(t, f)
	if !tt.HasText("无法加载数据,请稍后点[刷新数据]重试。") {
		t.Errorf("OK=false 应给无法加载提示;texts=%v", tt.Texts())
	}
	tt.Close()

	// 有快照但没有任何候选任务:全部完成
	f2 := newFakeDash()
	f2.vm = dashVM{OK: true, FetchedAt: dashTestNow.Format(time.RFC3339)}
	tt2 := newDashTester(t, f2)
	if !tt2.HasText("全部任务已完成") {
		t.Errorf("无候选任务时应显示全部完成;texts=%v", tt2.Texts())
	}
}

func TestDashFilterHelpers(t *testing.T) {
	d := sampleDashVM()
	if got := dashPlatforms(d); len(got) != 2 || got[0] != "乐学" || got[1] != "智慧树" {
		t.Errorf("dashPlatforms = %v", got)
	}
	ks := dashKinds(d)
	if len(ks) != 3 || ks[0] != "作业" || ks[1] != "考试/测验" || ks[2] != "话题讨论" {
		t.Errorf("dashKinds 应按 KIND_ORDER = %v", ks)
	}
	if n := dashCountRows(d, "all", nil); n != 15 {
		t.Errorf("总行数 = %d, want 15", n)
	}
	if n := dashCountRows(d, "乐学", nil); n != 14 {
		t.Errorf("乐学行数 = %d, want 14", n)
	}
	if n := dashCountRows(d, "all", []string{"话题讨论"}); n != 1 {
		t.Errorf("话题讨论行数 = %d, want 1", n)
	}
	if n := dashCountRows(d, "乐学", []string{"话题讨论"}); n != 0 {
		t.Errorf("乐学+话题讨论 = %d, want 0", n)
	}
	// 多选:作业 + 话题讨论
	if n := dashCountRows(d, "all", []string{"作业", "话题讨论"}); n != 14 {
		t.Errorf("作业+话题讨论 = %d, want 14", n)
	}

	fd := dashFilter(d, "乐学", []string{"作业"})
	if len(fd.Urgent) != 1 || fd.Urgent[0].Key != "u1" {
		t.Errorf("筛选后 urgent = %v", fd.Urgent)
	}
	if fd.ItemCnt != 13 {
		t.Errorf("筛选后 ItemCnt = %d, want 13", fd.ItemCnt)
	}
	if fd.CourseCnt != 1 {
		t.Errorf("筛选后 CourseCnt = %d, want 1", fd.CourseCnt)
	}
}

func TestDashFmt(t *testing.T) {
	if got := dashFmtLeft(2*time.Hour + 5*time.Minute); got != "剩 2时5分" {
		t.Errorf("dashFmtLeft = %q", got)
	}
	if got := dashFmtLeft(25 * time.Hour); got != "剩 1天1时" {
		t.Errorf("dashFmtLeft = %q", got)
	}
	if got := dashFmtLeft(-time.Minute); got != "已过期" {
		t.Errorf("dashFmtLeft = %q", got)
	}
	if got := dashFmtLive(2*time.Hour + 3*time.Minute + 4*time.Second); got != "02:03:04" {
		t.Errorf("dashFmtLive = %q", got)
	}
	if got := dashFmtLive(26*time.Hour + 3*time.Minute + 4*time.Second); got != "1天 02:03:04" {
		t.Errorf("dashFmtLive = %q", got)
	}
	if got := dashFmtLive(-time.Second); got != "已过期" {
		t.Errorf("dashFmtLive = %q", got)
	}
}

func TestHeroUrgentOthers(t *testing.T) {
	d := sampleDashVM()
	hero, ok := dashRow{}, false
	for _, r := range d.Urgent {
		if r.Key == "u1" {
			hero, ok = r, true
		}
	}
	if !ok {
		t.Fatal("样例里应有 u1")
	}
	if n := heroUrgentOthers(d, hero); n != 1 {
		t.Errorf("hero 在 urgent 里时另有 1 项,得到 %d", n)
	}
	// hero 不在 urgent 里(比如筛到只有 week):urgent 全量算
	other := d.Week[0]
	if n := heroUrgentOthers(d, other); n != 2 {
		t.Errorf("hero 不在 urgent 里时应有 2 项,得到 %d", n)
	}
}

// 像素回归:标题配色/间距/布局这类"看着才出来"的退步,靠文本断言抓不到。
// 固定样例数据 + 固定虚拟时钟 ⇒ 同机同字体下连跑两次结果一致。
// 基准依赖平台字体:换机器/改字体后用 MYGO_UPDATE_GOLDEN=1 重新生成
// (失败时会在同名 .got.png 留一张带差异的图,直接看它)。
func TestDashNativeGolden(t *testing.T) {
	f := newFakeDash()
	tt := ui.NewTesterWith(func() { dashboardNativeView(f.backend()) }, 1000, 820,
		ui.TesterOptions{Now: dashTestNow})
	defer tt.Close()
	golden.Match(t, tt, "testdata/dashboard.png")
}
