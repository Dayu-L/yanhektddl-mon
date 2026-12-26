package main

// 速查页的原生 UI 版(P3)。
//
// 结构与网页版一致:标题行(数据截至/设置/刷新)· 登录失效横幅 · 筛选胶囊
// (来源单选 + 类型多选 + 清除)· 主卡片(最近一项大号倒计时 + 去完成)·
// 分组卡片(已过期未提交 / 3 天内截止 / 7 天内截止 / 更远期任务 / 提交状态未知)·
// 右轨(已忽略 / 已完成)· 页脚。
//
// 与网页版的两处有损转换:
//   - 作业要求原文是 HTML,这边转 Markdown 后交给 ui/markdown(见 htmlmd.go);
//   - 网页版整行可点,这边改为标题即链接 + 「打开 ↗」按钮(避免嵌套点击冒泡问题)。

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// ---------------- 数据模型 ----------------

// dashRow 是 Row 的视图化投影(去掉抓取细节、补上忽略 key / 自动忽略标记)。
type dashRow struct {
	Course   string
	Kind     string
	Platform string
	Title    string
	End      string // RFC3339
	Status   string
	URL      string
	DescMD   string // 作业要求原文 → Markdown(空 = 没有说明)
	Key      string
	ID       string
	Done     bool
	NoNeed   bool
	Auto     bool
	Custom   bool
}

func (r dashRow) endTime() time.Time {
	t, _ := time.Parse(time.RFC3339, r.End)
	return t
}

func (r dashRow) match(plat string, kinds []string) bool {
	if plat != "all" && r.Platform != plat {
		return false
	}
	return len(kinds) == 0 || slices.Contains(kinds, r.Kind)
}

const (
	secMissed  = "missed"
	secUrgent  = "urgent"
	secWeek    = "week"
	secLater   = "later"
	secUnknown = "unknown"
	secDone    = "done"
	secIgnored = "ignored"
)

// dashRowGroups 与网页版 ROW_GROUPS 同序(计数、筛选都按它走)。
var dashRowGroups = []string{secMissed, secUrgent, secWeek, secLater, secUnknown, secDone, secIgnored}

// dashKindOrder 类型胶囊的固定顺序,未知类型排后面。
var dashKindOrder = []string{"作业", "考试/测验", "话题讨论", "问卷", "待办"}

type dashVM struct {
	OK        bool // 快照加载成功(否则页面显示"无法加载数据")
	FetchedAt string
	Missed    []dashRow
	Urgent    []dashRow
	Week      []dashRow
	Later     []dashRow
	Unknown   []dashRow
	Done      []dashRow
	Ignored   []dashRow
	CourseCnt int
	ItemCnt   int // 全部任务数(未筛选)/ 筛选后条数
}

func (d dashVM) section(sec string) []dashRow {
	switch sec {
	case secMissed:
		return d.Missed
	case secUrgent:
		return d.Urgent
	case secWeek:
		return d.Week
	case secLater:
		return d.Later
	case secUnknown:
		return d.Unknown
	case secDone:
		return d.Done
	case secIgnored:
		return d.Ignored
	}
	return nil
}

// dashAllRows 按 ROW_GROUPS 顺序拼出所有行(网页版 rowsOf)。
func dashAllRows(d dashVM) []dashRow {
	out := make([]dashRow, 0, 32)
	for _, g := range dashRowGroups {
		out = append(out, d.section(g)...)
	}
	return out
}

func dashPlatforms(d dashVM) []string {
	var seen []string
	for _, r := range dashAllRows(d) {
		if r.Platform != "" && !slices.Contains(seen, r.Platform) {
			seen = append(seen, r.Platform)
		}
	}
	return seen
}

func dashKinds(d dashVM) []string {
	present := map[string]bool{}
	var firstSeen []string
	for _, r := range dashAllRows(d) {
		if r.Kind == "" || present[r.Kind] {
			continue
		}
		present[r.Kind] = true
		firstSeen = append(firstSeen, r.Kind)
	}
	ordered := make([]string, 0, len(firstSeen))
	for _, k := range dashKindOrder {
		if present[k] {
			ordered = append(ordered, k)
		}
	}
	for _, k := range firstSeen {
		if !slices.Contains(dashKindOrder, k) {
			ordered = append(ordered, k)
		}
	}
	return ordered
}

// dashCountRows 计数口径与网页版一致:每组的数字反映"另一个维度当前选择"下的条数。
func dashCountRows(d dashVM, plat string, kinds []string) int {
	n := 0
	for _, r := range dashAllRows(d) {
		if r.match(plat, kinds) {
			n++
		}
	}
	return n
}

// dashFilter 按筛选条件裁剪数据并重算计数。
func dashFilter(d dashVM, plat string, kinds []string) dashVM {
	if plat == "all" && len(kinds) == 0 {
		return d
	}
	out := dashVM{OK: d.OK, FetchedAt: d.FetchedAt}
	pick := func(rows []dashRow) []dashRow {
		var res []dashRow
		for _, r := range rows {
			if r.match(plat, kinds) {
				res = append(res, r)
			}
		}
		return res
	}
	out.Missed, out.Urgent, out.Week = pick(d.Missed), pick(d.Urgent), pick(d.Week)
	out.Later, out.Unknown, out.Done, out.Ignored = pick(d.Later), pick(d.Unknown), pick(d.Done), pick(d.Ignored)
	courses := map[string]bool{}
	for _, r := range dashAllRows(out) {
		courses[r.Course] = true
	}
	out.CourseCnt = len(courses)
	out.ItemCnt = dashCountRows(d, plat, kinds)
	return out
}

// ---------------- 文案格式化(与网页版 fmtLeft / fmtLive / fmtDate 对齐) ----------------

func dashFmtDate(t time.Time) string {
	return fmt.Sprintf("%02d-%02d %02d:%02d", int(t.Month()), t.Day(), t.Hour(), t.Minute())
}

// dashFmtLeft 「剩 3天2时 / 剩 5时3分 / 剩 12分 / 已过期」。
func dashFmtLeft(ms time.Duration) string {
	if ms < 0 {
		return "已过期"
	}
	m := int(ms / time.Minute)
	d, h := m/1440, (m%1440)/60
	if d >= 1 {
		return fmt.Sprintf("剩 %d天%d时", d, h)
	}
	if h >= 1 {
		return fmt.Sprintf("剩 %d时%d分", h, m%60)
	}
	return fmt.Sprintf("剩 %d分", m)
}

// dashFmtLive 大号倒计时:「2天 01:43:25」或「01:43:25」或「已过期」。
func dashFmtLive(ms time.Duration) string {
	if ms < 0 {
		return "已过期"
	}
	total := int(ms / time.Second)
	d := total / 86400
	hh := (total % 86400) / 3600
	mm := (total % 3600) / 60
	ss := total % 60
	if d > 0 {
		return fmt.Sprintf("%d天 %02d:%02d:%02d", d, hh, mm, ss)
	}
	return fmt.Sprintf("%02d:%02d:%02d", hh, mm, ss)
}

// ---------------- 后端 ----------------

type dashBackend struct {
	Load              func() dashVM
	RefreshStart      func() error // 立即返回(true=已开始/已在跑)
	RefreshStatus     func() bool  // 刷新是否仍在跑
	LoginRequired     func() bool
	ZhsLoginIssue     func() string // 非空=智慧树登录失效,速查页显示通知栏
	LoginZhs          func() error  // 快捷入口:直接启动智慧树单源登录
	Ignore            func(key string, ignored bool) error
	SetCustomTodoDone func(id string, done bool) error
	OpenURL           func(url string)
	OpenSettings      func()
	OpenLogin         func(fromBanner bool)
	OpenCustomTodo    func(id string) // id="" 新建;否则编辑该条
}

// nativeDashReload 原生速查窗口的"重新读快照"入口:登录成功/刷新落盘新快照后
// 由后台 goroutine 调用,让已打开的速查窗口自动刷新待办事项表一次。
var (
	nativeDashMu     sync.RWMutex
	nativeDashReload func()
)

func setNativeDashReload(fn func()) {
	nativeDashMu.Lock()
	nativeDashReload = fn
	nativeDashMu.Unlock()
}

// reloadDashboard 通知已打开的速查窗口重读快照(没有窗口时什么也不做)。
// 写入来自登录/刷新 goroutine,读取在 UI 侧注册;真正的信号更新会由窗口
// 注册的回调投递到 UI 线程(ctx.Post),不能在后台 goroutine 直接改响应式状态。
func reloadDashboard() {
	nativeDashMu.RLock()
	fn := nativeDashReload
	nativeDashMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func toDashRows(rs []*Row) []dashRow {
	out := make([]dashRow, 0, len(rs))
	for _, r := range rs {
		descMD := htmlToMarkdown(r.Full)
		if r.Custom {
			// 自定义待办的备注是纯文本,不按 HTML 解析(避免被当标签删掉)
			descMD = r.Full
		}
		out = append(out, dashRow{
			Course: r.Course, Kind: r.Kind, Platform: r.Platform, Title: r.Title,
			End: r.End.Format(time.RFC3339), Status: r.Status, URL: r.URL,
			Key: ignoreKey(r.Zy, r.ID), ID: r.ID, Done: r.Done, NoNeed: r.NoNeed,
			Auto: r.AutoIgnored, Custom: r.Custom, DescMD: descMD,
		})
	}
	return out
}

// loadDashVM 直接从快照 + 自定义待办算速查页数据(与旧 /api/data 同一套分组:buildReport)。
func loadDashVM() dashVM {
	snap, err := loadSnapshot()
	custom := loadCustomTodos()
	if err != nil {
		if len(custom) == 0 {
			return dashVM{}
		}
		// 只有自定义待办、还没抓过课程:也要能看速查页
		snap = &Snapshot{}
	}
	rep := buildSnapshotReportWith(snap, custom, refreshDays, loadIgnored())
	return dashVM{
		OK:        true,
		FetchedAt: snap.FetchedAt,
		Missed:    toDashRows(rep.Bucket.Missed),
		Urgent:    toDashRows(rep.Bucket.Urgent),
		Week:      toDashRows(rep.Bucket.Week),
		Later:     toDashRows(rep.Bucket.Later),
		Unknown:   toDashRows(rep.Bucket.Unknown),
		Done:      toDashRows(rep.Bucket.Done),
		Ignored:   toDashRows(rep.Bucket.Ignored),
		CourseCnt: len(snap.Courses),
		ItemCnt:   len(rep.Rows),
	}
}

func realDashBackend() *dashBackend {
	return &dashBackend{
		Load: loadDashVM,
		RefreshStart: func() error {
			// 已有刷新在跑(startRefresh 返回 false)也照样轮询等它结束
			startRefresh(refreshDays)
			return nil
		},
		RefreshStatus: refreshRunning,
		LoginRequired: loginRequired,
		ZhsLoginIssue: zhsLoginIssue,
		LoginZhs: func() error {
			ok, why := startSourceLogin(sourceZhs)
			if !ok {
				if why == "" {
					why = "无法启动智慧树登录"
				}
				return fmt.Errorf("%s", why)
			}
			return nil
		},
		Ignore: func(key string, ignored bool) error { return setIgnored(key, ignored) },
		SetCustomTodoDone: func(id string, done bool) error {
			_, err := setCustomTodoDone(id, done)
			return err
		},
		OpenURL: func(u string) {
			if strings.TrimSpace(u) == "" {
				return
			}
			target := u
			go func() { _ = mygo.Shell.OpenExternal(target) }()
		},
		OpenSettings: openSettingsWindow,
		OpenLogin:    func(fromBanner bool) { openLoginWindow(fromBanner) },
		OpenCustomTodo: func(id string) {
			if id == "" {
				openCustomTodoWindowNew()
				return
			}
			openCustomTodoWindowEdit(id)
		},
	}
}

// ---------------- 样式 ----------------

var (
	dashMuted = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	dashCard  = s.Of(s.Background(s.Palette.Surface), s.Radius(12), s.Padding(16), s.Gap(10),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	dashCardTight = s.Of(s.Background(s.Palette.Surface), s.Radius(12), s.Padding(8, 14), s.Gap(4),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	dashSectionTitle = s.Of(s.FontSize(15), s.FontWeight(s.Semibold))
)

// platformColors 平台标签配色:乐学蓝 / 智慧树绿 / 自定义紫。
func platformColors(platform string) (bg, fg string) {
	switch platform {
	case platformZhs:
		return "#eaf6ee", "#2f7a4d"
	case platformCustom:
		return "#f3eefe", "#6b46c1"
	}
	return "#eef3fb", "#3a5f9e"
}

func dashPlatformTag(platform string) s.Attr {
	bg, fg := platformColors(platform)
	return s.Of(s.FontSize(11), s.Padding(1, 6), s.Radius(6),
		s.Background(s.Hex(bg)), s.TextColor(s.Hex(fg)), s.NoWrap(true))
}

// dashChip 筛选胶囊:选中态深底浅字,并且**显式成对**声明 hover/pressed 配色
// (按钮自带的 hover 只换背景,不换文字颜色;见 docs/native-ui-feasibility.md §8)。
func dashChip(key, label string, pressed func() bool, count func() int, onClick func()) ui.Element {
	selected := s.Of(
		s.Background(s.Palette.Text),
		s.TextColor(s.Palette.InverseText),
		s.Hover(s.Background(s.Palette.Text), s.TextColor(s.Palette.InverseText)),
		s.Pressed(s.Background(s.Palette.Text), s.TextColor(s.Palette.InverseText)),
		s.BorderColor(s.Palette.Text),
	)
	return ui.Button(func() string { return fmt.Sprintf("%s %d", label, count()) }).
		Key(key).OnClick(onClick).Style(s.Of(
		s.FontSize(12), s.Padding(4, 12), s.Radius(999),
		s.Background(s.Palette.Surface),
		s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Cursor(s.CursorPointer),
	), s.When(pressed, selected))
}

// ---------------- 视图 ----------------

// dashboardNativeView 是速查窗口的内容。
func dashboardNativeView(be *dashBackend) {
	ctx := ui.Current()

	data := ui.NewSignalFunc(be.Load(), nil)
	plat := ui.NewSignal("all")
	kinds := ui.NewSignalFunc([]string{}, nil)
	openMap := ui.NewSignalFunc(map[string]bool{}, nil)
	expanded := ui.NewSignalFunc(map[string]bool{}, nil)
	now := ui.NewSignal(ctx.Now())
	refreshing := ui.NewSignal(false)
	finding := ui.NewSignal("")
	loginReq := ui.NewSignal(be.LoginRequired())
	zhsIssue := func() string {
		if be.ZhsLoginIssue == nil {
			return ""
		}
		return be.ZhsLoginIssue()
	}
	zhsReq := ui.NewSignal(zhsIssue())
	zhsStarting := ui.NewSignal(false)

	// 每秒跳一次倒计时
	var tick func()
	tick = func() {
		now.Set(ctx.Now())
		ctx.After(time.Second, tick)
	}
	ctx.After(time.Second, tick)

	// 登录失效状态:5 分钟对一次(与网页版一致)
	var checkLogin func()
	checkLogin = func() {
		loginReq.Set(be.LoginRequired())
		zhsReq.Set(zhsIssue())
		ctx.After(5*time.Minute, checkLogin)
	}
	ctx.After(5*time.Minute, checkLogin)

	// 数据刷新后:清掉数据里已不存在的筛选值,再替换数据
	applyData := func(vm dashVM) {
		if p := plat.Get(); p != "all" && !slices.Contains(dashPlatforms(vm), p) {
			plat.Set("all")
		}
		if ks := kinds.Get(); len(ks) > 0 {
			avail := dashKinds(vm)
			kept := make([]string, 0, len(ks))
			for _, k := range ks {
				if slices.Contains(avail, k) {
					kept = append(kept, k)
				}
			}
			if len(kept) != len(ks) {
				kinds.Set(kept)
			}
		}
		data.Set(vm)
		loginReq.Set(be.LoginRequired())
		zhsReq.Set(zhsIssue())
	}
	// 刷新/登录在后台 goroutine 里落盘后调用 reloadDashboard:读盘可以留在后台,
	// 但改信号必须在 UI 线程执行(mygo 的响应式标记表不是线程安全的,
	// 从后台直接 Set 会和定时器/渲染线程并发写 map,触发 fatal error: concurrent map writes)。
	setNativeDashReload(func() {
		vm := be.Load()
		ctx.Post(func() { applyData(vm) })
	})
	ui.OnCleanup(func() { setNativeDashReload(nil) })

	filtered := func() dashVM { return dashFilter(data.Get(), plat.Get(), kinds.Get()) }
	filterActive := func() bool { return plat.Get() != "all" || len(kinds.Get()) > 0 }

	setOpen := func(key string) {
		m := openMap.Get()
		next := make(map[string]bool, len(m)+1)
		for k, v := range m {
			next[k] = v
		}
		if next[key] {
			delete(next, key)
		} else {
			next[key] = true
		}
		openMap.Set(next)
	}
	setExpanded := func(sec string) {
		m := expanded.Get()
		next := make(map[string]bool, len(m)+1)
		for k, v := range m {
			next[k] = v
		}
		next[sec] = true
		expanded.Set(next)
	}

	// 「刷新数据」:启动全量刷新后轮询状态,结束后重读快照
	pollGen := 0
	var pollRefresh func(gen int)
	pollRefresh = func(gen int) {
		if gen != pollGen {
			return
		}
		if be.RefreshStatus() {
			ctx.After(800*time.Millisecond, func() { pollRefresh(gen) })
			return
		}
		// 刚启动时 startRefresh 已经同步置了 running,这里看 false 就确实结束了
		applyData(be.Load())
		refreshing.Set(false)
	}
	doRefresh := func() {
		if refreshing.Get() {
			return
		}
		refreshing.Set(true)
		finding.Set("")
		if err := be.RefreshStart(); err != nil {
			refreshing.Set(false)
			finding.Set("刷新失败,请稍后点[刷新数据]重试。")
			return
		}
		pollGen++
		pollRefresh(pollGen)
	}

	doIgnore := func(key string, ignored bool) {
		go func() {
			err := be.Ignore(key, ignored)
			ctx.Post(func() {
				if err != nil {
					finding.Set("忽略状态保存失败,请稍后重试。")
					return
				}
				applyData(be.Load())
			})
		}()
	}

	doCustomDone := func(id string, done bool) {
		go func() {
			err := be.SetCustomTodoDone(id, done)
			ctx.Post(func() {
				if err != nil {
					finding.Set("待办状态保存失败,请稍后重试。")
					return
				}
				applyData(be.Load())
			})
		}()
	}

	togglePlat := func(p string) {
		if plat.Get() == p {
			plat.Set("all")
		} else {
			plat.Set(p)
		}
	}
	toggleKind := func(k string) {
		if k == "all" {
			kinds.Set([]string{})
			return
		}
		cur := kinds.Get()
		next := make([]string, 0, len(cur))
		found := false
		for _, x := range cur {
			if x == k {
				found = true
				continue
			}
			next = append(next, x)
		}
		if !found {
			next = append(next, k)
		}
		kinds.Set(next)
	}

	// 图标按钮(对齐网页版 .iconbtn:透明底、hover 出浅底、文字色变深)
	iconBtn := func(key, label string, size float32, icon func() *ui.SVG, onClick func()) ui.Element {
		return ui.Button("").Label(label).Key(key).OnClick(onClick).Children(func() {
			ui.Icon(icon).Style(s.Of(s.Width(size), s.Height(size)))
		}).Style(s.Of(
			s.Padding(6), s.Radius(6), s.Background(s.Transparent), s.BorderWidth(0),
			s.TextColor(s.Palette.TextMuted),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
			s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
			s.Cursor(s.CursorPointer),
		))
	}

	// 行渲染
	rowView := func(r dashRow, mode string) {
		// 标题颜色对齐网页版 .r-title:正文色(黑),弱化行(已完成/已忽略)用 muted、字重 400
		titleStyle := s.Of(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true),
			s.TextColor(s.Palette.Text), s.Hover(s.TextColor(s.Palette.Text)))
		if mode == "ignored" || mode == "done" {
			titleStyle = s.Of(s.FontSize(14), s.FontWeight(s.Regular), s.SingleLine(true),
				s.TextColor(s.Palette.TextMuted), s.Hover(s.TextColor(s.Palette.TextMuted)))
		}
		// 行距:上下 11(原 6,对齐网页版 .row),行与行之间加一条细分隔线(--rule #f0f0f0)
		ui.Column().Style(s.Of(s.Gap(6), s.Padding(11, 2),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Hex("#f0f0f0")))).Children(func() {
			ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
				ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))).Children(func() {
					switch {
					case r.URL != "":
						ui.Link(r.Title, r.URL).Key("title-" + r.Key).Style(titleStyle)
					case r.Custom && be.OpenCustomTodo != nil:
						ui.Link(r.Title, "").Key("title-" + r.Key).OnClick(func() {
							be.OpenCustomTodo(r.ID)
						}).Style(titleStyle)
					default:
						ui.Text(r.Title).Key("title-" + r.Key).Style(titleStyle)
					}
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6))).Children(func() {
						if r.Platform != "" {
							ui.Text(r.Platform).Style(dashPlatformTag(r.Platform))
						}
						sub := r.Course + " · " + r.Kind
						if r.Custom {
							// 来源标签已经写了「自定义」,副标题只留类型,避免重复
							sub = r.Kind
						}
						if r.NoNeed {
							sub += " · 无需提交"
						}
						ui.Text(sub).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted),
							s.SingleLine(true), s.Grow(1), s.MinWidth(0)))
					})
				})
				ui.Column().Style(s.Of(s.Align(s.End), s.Gap(2), s.Width(92))).Children(func() {
					end := r.endTime()
					ui.Text(dashFmtDate(end)).Style(s.Of(s.FontSize(13), s.TextColor(s.Palette.Text), s.NoWrap(true)))
					ui.Text(func() string { return dashFmtLeft(end.Sub(now.Get())) }).Style(s.Of(
						s.FontSize(12), s.NoWrap(true), s.TextColor(s.Palette.TextMuted)))
				})
				ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6), s.Justify(s.End))).Children(func() {
					switch mode {
					case "ignored":
						if !r.Auto {
							iconBtn("unignore-"+r.Key, "取消忽略", 14,
								func() *ui.SVG { return iconUndo },
								func() { doIgnore(r.Key, false) })
						}
					case "done":
						// 自定义待办完成后给恢复按钮(与已忽略行的「取消忽略」同一图标风格)
						if r.Custom && be.SetCustomTodoDone != nil {
							iconBtn("undone-"+r.Key, "恢复未完成", 14,
								func() *ui.SVG { return iconUndo },
								func() { doCustomDone(r.ID, false) })
						}
					default:
						if r.DescMD != "" {
							iconBtn("detail-"+r.Key, "任务说明", 15,
								func() *ui.SVG {
									if openMap.Get()[r.Key] {
										return iconChevU
									}
									return iconChevD
								},
								func() { setOpen(r.Key) })
						}
						if r.Custom {
							// 自定义待办:展开 → 编辑 → 完成(不再显示忽略按钮)
							if be.OpenCustomTodo != nil {
								iconBtn("edit-"+r.Key, "编辑待办", 14,
									func() *ui.SVG { return iconEdit },
									func() { be.OpenCustomTodo(r.ID) })
							}
							if be.SetCustomTodoDone != nil {
								iconBtn("done-"+r.Key, "完成", 14,
									func() *ui.SVG { return iconCheck },
									func() { doCustomDone(r.ID, true) })
							}
						} else {
							if r.URL != "" {
								iconBtn("open-"+r.Key, "在新标签页打开任务", 14,
									func() *ui.SVG { return iconExt },
									func() { be.OpenURL(r.URL) })
							}
							iconBtn("ignore-"+r.Key, "忽略此任务", 14,
								func() *ui.SVG { return iconEyeOff },
								func() { doIgnore(r.Key, true) })
						}
					}
				})
			})
			ui.Show(func() bool { return r.DescMD != "" && openMap.Get()[r.Key] }, func() {
				md := r.DescMD
				if len([]rune(md)) > 800 {
					md = truncateRunes(md, 800) + "\n\n……(完整说明见作业页)"
				}
				markdown.View(md, nil)
			})
		})
	}

	// 分组卡片
	type secOpts struct {
		title string
		cap   int
		mode  string
		dot   bool
	}
	renderSection := func(sec string, opts secOpts, rows func() []dashRow) {
		ui.Show(func() bool { return len(rows()) > 0 }, func() {
			ui.Column().Style(dashCardTight).Children(func() {
				ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(8))).Children(func() {
					if opts.dot {
						ui.Column().Style(s.Of(s.Width(8), s.Height(8), s.Radius(999), s.Background(s.Palette.Danger)))
					}
					ui.Text(func() string { return fmt.Sprintf("%s %d 项", opts.title, len(rows())) }).
						Style(dashSectionTitle)
					ui.Row().Style(s.Of(s.Grow(1)))
					if opts.cap > 0 {
						ui.Show(func() bool {
							return !expanded.Get()[sec] && len(rows()) > opts.cap
						}, func() {
							ui.Button("").Label("展开全部").Key("more-" + sec).Children(func() {
								ui.Icon(iconChevrons).Style(s.Of(s.Width(12), s.Height(12)))
								ui.Text("展开全部").Style(s.NoWrap(true))
							}).OnClick(func() { setExpanded(sec) })
						})
					}
				})
				ui.For(func() []dashRow {
					all := rows()
					if opts.cap > 0 && !expanded.Get()[sec] && len(all) > opts.cap {
						return all[:opts.cap]
					}
					return all
				}, func(r dashRow) string { return sec + "|" + r.Key }, func(r dashRow) {
					rowView(r, opts.mode)
				})
			})
		})
	}

	heroOf := func(d dashVM) (dashRow, bool) {
		cands := make([]dashRow, 0, len(d.Urgent)+len(d.Week)+len(d.Later)+len(d.Unknown))
		cands = append(cands, d.Urgent...)
		cands = append(cands, d.Week...)
		cands = append(cands, d.Later...)
		cands = append(cands, d.Unknown...)
		var best dashRow
		found := false
		for _, r := range cands {
			if !found || !r.endTime().After(best.endTime()) {
				best, found = r, true
			}
		}
		return best, found
	}

	// 平台小标签(动态配色:乐学蓝 / 智慧树绿)
	platTagOf := func(name func() string) s.Attr {
		return s.Of(s.FontSize(11), s.Padding(1, 6), s.Radius(6), s.NoWrap(true),
			s.Background(func() s.Color { bg, _ := platformColors(name()); return s.Hex(bg) }),
			s.TextColor(func() s.Color { _, fg := platformColors(name()); return s.Hex(fg) }))
	}

	// ---- 页面骨架 ----
	pageStyle := s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
		s.Padding(20, 24, 12, 24), s.Gap(12))

	ui.Column().Style(pageStyle).Children(func() {
		// 标题行(固定)
		ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
			ui.Image(iconMark).Style(s.Of(s.Width(26), s.Height(26)))
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))).Children(func() {
				ui.Text("延河课堂 DDL").Style(s.Of(s.FontSize(24), s.FontWeight(s.Bold)))
				ui.Show(func() bool { return finding.Get() != "" }, func() {
					ui.Text(func() string { return finding.Get() }).Style(s.Of(s.FontSize(12),
						s.TextColor(s.Palette.Danger), s.LineHeight(1.5)))
				})
			})
			ui.Text(func() string {
				if refreshing.Get() {
					return "数据截至 抓取中…"
				}
				d := filtered()
				ts := "—"
				if d.FetchedAt != "" {
					if t, err := time.Parse(time.RFC3339, d.FetchedAt); err == nil {
						ts = dashFmtDate(t.In(TZ))
					}
				}
				return "数据截至 " + ts
			}).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
			ui.Button("").Label("新建待办").Key("new-todo").Children(func() {
				ui.Icon(iconPlus).Style(s.Of(s.Width(14), s.Height(14)))
				ui.Text("新建待办").Style(s.NoWrap(true))
			}).OnClick(func() {
				if be.OpenCustomTodo != nil {
					go be.OpenCustomTodo("")
				}
			})
			ui.Button("").Label("设置").Key("settings").Children(func() {
				ui.Icon(iconGear).Style(s.Of(s.Width(14), s.Height(14)))
				ui.Text("设置").Style(s.NoWrap(true))
			}).OnClick(func() {
				if be.OpenSettings != nil {
					go be.OpenSettings()
				}
			})
			ui.Button("").Label("刷新数据").Key("refresh").Disabled(refreshing).Children(func() {
				ui.Icon(iconRefresh).Style(s.Of(s.Width(14), s.Height(14)))
				ui.Text(func() string {
					if refreshing.Get() {
						return "抓取中…"
					}
					return "刷新数据"
				}).Style(s.NoWrap(true))
			}).OnClick(doRefresh)
			ui.Show(refreshing, func() { ui.Spinner().Style(s.Of(s.Width(18), s.Height(18))) })
		})

		// 登录失效横幅
		ui.Show(loginReq, func() {
			ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10), s.Padding(10, 14), s.Radius(10),
				s.Background(s.Hex("#fff7e6")), s.BorderWidth(1), s.BorderColor(s.Hex("#f0d7a7")))).Children(func() {
				ui.Text("登录状态已失效,新数据抓不下来了(本机已存数据不受影响)。").
					Style(s.Of(s.FontSize(13), s.TextColor(s.Hex("#7a5a12")), s.Grow(1)))
				ui.Button("重新登录 →").Key("relogin").OnClick(func() {
					if be.OpenLogin != nil {
						go be.OpenLogin(true)
					}
				})
			})
		})

		// 智慧树登录失效通知栏:可选数据源失效不影响乐学,给一个直接登录的快捷入口
		ui.Show(func() bool { return zhsReq.Get() != "" }, func() {
			ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10), s.Padding(10, 14), s.Radius(10),
				s.Background(s.Hex("#eef7ee")), s.BorderWidth(1), s.BorderColor(s.Hex("#c6dfc9")))).Children(func() {
				ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))).Children(func() {
					ui.Text("智慧树登录已失效,共享课与智慧课程暂时抓不到(乐学数据不受影响)。").
						Style(s.Of(s.FontSize(13), s.TextColor(s.Hex("#2f5a36"))))
					ui.Text(func() string { return zhsReq.Get() }).Style(s.Of(s.FontSize(12),
						s.TextColor(s.Hex("#4f7a55")), s.LineHeight(1.4)))
				})
				ui.Button(func() string {
					if zhsStarting.Get() {
						return "正在打开…"
					}
					return "登录智慧树 →"
				}).Key("zhs-relogin").Disabled(zhsStarting).OnClick(func() {
					if be.LoginZhs == nil {
						finding.Set("无法启动智慧树登录,请到设置页登录。")
						return
					}
					if zhsStarting.Get() {
						return
					}
					zhsStarting.Set(true)
					finding.Set("")
					go func() {
						err := be.LoginZhs()
						ctx.Post(func() {
							zhsStarting.Set(false)
							if err != nil {
								finding.Set("无法启动智慧树登录:" + err.Error())
							}
						})
					}()
				})
			})
		})

		// 筛选胶囊(固定)
		ui.Show(func() bool {
			d := data.Get()
			return len(dashPlatforms(d)) > 1 || len(dashKinds(d)) > 1 || filterActive()
		}, func() {
			ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6), s.Wrap(true))).Children(func() {
				ui.Show(func() bool { return len(dashPlatforms(data.Get())) > 1 }, func() {
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6))).Children(func() {
						ui.Text("来源").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
						dashChip("source-all", "全部",
							func() bool { return plat.Get() == "all" },
							func() int { return dashCountRows(data.Get(), "all", kinds.Get()) },
							func() { plat.Set("all") })
						ui.For(func() []string { return dashPlatforms(data.Get()) },
							func(p string) string { return p },
							func(p string) {
								pp := p
								dashChip("source-"+pp, pp,
									func() bool { return plat.Get() == pp },
									func() int { return dashCountRows(data.Get(), pp, kinds.Get()) },
									func() { togglePlat(pp) })
							})
					})
				})
				ui.Show(func() bool { return len(dashKinds(data.Get())) > 1 }, func() {
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6), s.Wrap(true))).Children(func() {
						ui.Text("类型").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
						dashChip("kind-all", "全部",
							func() bool { return len(kinds.Get()) == 0 },
							func() int { return dashCountRows(data.Get(), plat.Get(), nil) },
							func() { toggleKind("all") })
						ui.For(func() []string { return dashKinds(data.Get()) },
							func(k string) string { return k },
							func(k string) {
								kk := k
								dashChip("kind-"+kk, kk,
									func() bool { return slices.Contains(kinds.Get(), kk) },
									func() int { return dashCountRows(data.Get(), plat.Get(), []string{kk}) },
									func() { toggleKind(kk) })
							})
					})
				})
				ui.Show(filterActive, func() {
					ui.Button("清除筛选").Key("clear-filters").OnClick(func() {
						plat.Set("all")
						kinds.Set([]string{})
					})
				})
			})
		})

		// 滚动内容区
		ui.ScrollView().Style(s.Of(s.Grow(1))).Children(func() {
			ui.Column().Style(s.Of(s.Gap(14), s.Padding(0, 2, 12, 2))).Children(func() {
				ui.Show(func() bool { return !data.Get().OK && !refreshing.Get() }, func() {
					ui.Column().Style(dashCard).Children(func() {
						ui.Text("无法加载数据,请稍后点[刷新数据]重试。").
							Style(s.Of(s.FontSize(14), s.TextColor(s.Palette.TextMuted)))
					})
				})

				ui.Show(func() bool { return data.Get().OK }, func() {
					ui.Row().Style(s.Of(s.Align(s.Start), s.Gap(14))).Children(func() {
						// ===== 主列 =====
						ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(14))).Children(func() {
							// 1) 筛选导致空
							ui.Show(func() bool {
								d := filtered()
								return d.ItemCnt == 0 && filterActive()
							}, func() {
								ui.Column().Style(dashCard).Children(func() {
									ui.Text("当前筛选下没有任务").Style(s.Of(s.FontSize(18), s.FontWeight(s.Bold)))
								})
							}, func() {
								// 2) 有最近一项 -> hero;没有 -> 全部完成
								ui.Show(func() bool {
									_, ok := heroOf(filtered())
									return ok
								}, func() {
									ui.Column().Style(dashCard).Children(func() {
										ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(18))).Children(func() {
											ui.Text(func() string {
												hr, ok := heroOf(filtered())
												if !ok {
													return "--:--:--"
												}
												return dashFmtLive(hr.endTime().Sub(now.Get()))
											}).Style(s.Of(s.FontSize(44), s.FontWeight(s.Bold), s.NoWrap(true),
												s.TextColor(s.Palette.Accent)))
											ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(5))).Children(func() {
												ui.Link(func() string {
													hr, _ := heroOf(filtered())
													return hr.Title
												}, "").Key("hero-title").OnClick(func() {
													hr, ok := heroOf(filtered())
													if !ok {
														return
													}
													if hr.Custom && hr.URL == "" {
														if be.OpenCustomTodo != nil {
															be.OpenCustomTodo(hr.ID)
														}
														return
													}
													be.OpenURL(hr.URL)
												}).Style(s.Of(s.FontSize(18), s.FontWeight(s.Bold), s.SingleLine(true),
													s.TextColor(s.Palette.Text), s.Hover(s.TextColor(s.Palette.Text))))
												ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6))).Children(func() {
													ui.Show(func() bool {
														hr, ok := heroOf(filtered())
														return ok && hr.Platform != ""
													}, func() {
														ui.Text(func() string {
															hr, _ := heroOf(filtered())
															return hr.Platform
														}).Style(platTagOf(func() string {
															hr, _ := heroOf(filtered())
															return hr.Platform
														}))
													})
													ui.Text(func() string {
														hr, ok := heroOf(filtered())
														if !ok {
															return ""
														}
														if hr.Custom {
															return hr.Kind + " · 截止 " + dashFmtDate(hr.endTime())
														}
														return hr.Course + " · " + hr.Kind + " · 截止 " + dashFmtDate(hr.endTime())
													}).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)))
												})
											})
											heroAction := func() string {
												hr, ok := heroOf(filtered())
												if ok && hr.Custom && hr.URL == "" {
													return "编辑待办"
												}
												return "去完成"
											}
											ui.PrimaryButton("").Label(func() string { return heroAction() }).Key("hero-go").Children(func() {
												ui.Text(func() string { return heroAction() }).Style(s.NoWrap(true))
												ui.Icon(iconArrow).Style(s.Of(s.Width(15), s.Height(15)))
											}).OnClick(func() {
												hr, ok := heroOf(filtered())
												if !ok {
													return
												}
												if hr.Custom && hr.URL == "" {
													if be.OpenCustomTodo != nil {
														be.OpenCustomTodo(hr.ID)
													}
													return
												}
												be.OpenURL(hr.URL)
											})
										})
									})
								}, func() {
									ui.Column().Style(dashCard).Children(func() {
										ui.Text("全部任务已完成").Style(s.Of(s.FontSize(20), s.FontWeight(s.Bold)))
									})
								})
							})

							// 3) 分组卡片
							renderSection(secMissed, secOpts{title: "已过期未提交", dot: true},
								func() []dashRow { return filtered().Missed })
							renderSection(secUrgent, secOpts{title: "3 天内截止"},
								func() []dashRow { return filtered().Urgent })
							renderSection(secWeek, secOpts{title: "7 天内截止"},
								func() []dashRow { return filtered().Week })
							renderSection(secLater, secOpts{title: "更远期任务", cap: 6},
								func() []dashRow { return filtered().Later })
							renderSection(secUnknown, secOpts{title: "提交状态未知"},
								func() []dashRow { return filtered().Unknown })
						})

						// ===== 右轨(已忽略 / 已完成) =====
						ui.Show(func() bool {
							d := filtered()
							return len(d.Ignored)+len(d.Done) > 0
						}, func() {
							ui.Column().Style(s.Of(s.Width(340), s.Gap(14))).Children(func() {
								renderSection(secIgnored, secOpts{title: "已忽略", cap: 6, mode: "ignored"},
									func() []dashRow { return filtered().Ignored })
								renderSection(secDone, secOpts{title: "已完成", cap: 6, mode: "done"},
									func() []dashRow { return filtered().Done })
							})
						})
					})
				})

			})
		})
	})
}

// openNativeDashboardWindow 打开原生 UI 的速查窗口(角色仍是 roleDashboard)。
func openNativeDashboardWindow() {
	be := realDashBackend()
	width, height := defaultWindowSize(1180, 880)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           appTitle,
		Width:           width,
		Height:          height,
		MinWidth:        860,
		MinHeight:       560,
		StateKey:        roleDashboard.stateKey(),
		BackgroundColor: shellBgColor,
		Content:         ui.View(func() { dashboardNativeView(be) }),
	})
	watchWindow(w, roleDashboard)
	adoptRole(w, roleDashboard)
	if w.IsDestroyed() {
		return
	}
	fitOnScreen(w)
	logger.Printf(">> 已打开速查窗口(原生 UI)")
}
