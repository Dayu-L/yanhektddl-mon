# 乐学新版 zy-cdc 接口调查(与 zy-eclass 对比)

结论先行:

1. **zy-cdc 与 zy-eclass 是同一后端**,只是前端换成了 Next.js。同一份 `/api/*` 在两个域名下
   返回**逐字节相同**的响应,连 DNS 都指向同一台机器。
2. 因此"哪个站抓取更快"这个问题本身不成立 —— **快的不是域名,是端点**。两个域名都支持下面
   新用的那批端点,现在就能在老站上先换端点、收益完全一样。
3. 有了会话 cookie **深扫完全不用开浏览器**:Go 里 61 个请求并发打,1.6–2.0 秒,
   与浏览器里取到的数据逐字节相同(见第 5 节)。
4. 用新端点(方案 C+)后,深扫从 **86 请求 / 751 KB / 3.9–5.0 s** 降到
   **61 请求 / 275 KB / 1.7–2.0 s**;快路径能砍掉逐条详情(`/api/todos` 1 请求 2.7 KB 已含
   全部待办与课程名)。再加上"用轻量文档当代替页面",前端启动成本从 3–8 s 降到 ~80 ms。

## 1. 两个域名的关系

| 项 | 值 |
|---|---|
| DNS | `zy-cdc` / `zy-eclass` / `zy-identity` 全部解析到 `10.0.21.144` |
| 前端 | zy-cdc = Next.js(App Router + Turbopack,i18next 多语言,默认 `/en`);zy-eclass = legacy SPA |
| 产品 | `zy-cdc/manifest.json` 自报 `{"name":"Tronclass","description":"lms web"}` |
| 鉴权 | `/api/*` 未登录 302 → `zy-identity.bit.edu.cn/auth/realms/bit/protocol/cas/login?service=...`(Keycloak + CAS 协议),发 `session=V2-...` + `X-SESSION-ID` |
| API 前缀 | 同源 `/api/*`(nginx 反代),没有独立 api 域名 |
| CORS | `access-control-allow-origin: *` + `allow-credentials: true`(按规范浏览器仍会拒绝带凭据的跨域,只能在自家源内 fetch) |

实测:同一账号、同一轮会话里,对两个域名跑同一套端点,响应**字节数完全一致**
(深扫 751,353 B;方案 C 236,941 B;方案 C+ 274,924 B,两个域名分毫不差),
待办条数、课程列表、字段名、字段顺序都相同。**没有"新接口"这回事,只有"新端点"。**

## 2. 学生侧端点清单(实测)

图例:✅ 直接可用 / ⚠️ 学生身份受限 / ❌ 空

| 端点 | 状态 | 用途 |
|---|---|---|
| `/api/todos?no-intercept=true` | ✅ | 全站跨课程待办(未提交且未过期),1 请求拿全 |
| `/api/courses/{id}/todos` | ✅ | 单课待办,比全局多条请求,没必要用 |
| `/api/my-courses` | ✅ | 本人 15 门课(含院系/学期/学年/课程号/教师/起止日期) |
| `/api/courses/{id}/homework-activities?page=1&page_size=100` | ✅ | **作业列表 + 提交状态 + 描述**,分页字段 `total/pages` 正常 |
| `/api/courses/{id}/questionnaire-list?page=1&page_size=100` | ✅ | 问卷列表 + 描述 |
| `/api/courses/{id}/exam-list?page=1&page_size=100` | ✅ | 考试列表(有 `end_time`/`is_closed`,无描述) |
| `/api/courses/{id}/exams` | ✅ | 考试列表(含 `description`,体积大) |
| `/api/courses/{id}/submitted-exams?no-intercept=true` | ✅ | 已提交考试 id 列表(极轻,15 门课合计 299 B) |
| `/api/courses/{id}/activities?sub_course_id=0` | ✅ | 全活动(含 page/video 等噪音),旧深扫在用 |
| `/api/activities/{id}` | ✅ | 单活动详情(`user_submit_count` / `data.description`) |
| `/api/courses/{id}/topic-categories` | ✅ | 论坛分类,无截止时间 |
| `/api/course/{id}/activity-submission-status` | ⚠️ | 学生 403 |
| `/api/course/{id}/homework-student-status` | ❌ | 学生返回 `[]` |
| `/api/course/{id}/exam-student-status` | ❌ | 学生返回 `[]` |
| `/api/courses/{id}/catalog-activities` | ❌ | 学生返回空 |

### 关键字段

`/api/courses/{id}/homework-activities` 的每条作业自带:

```
id, title, type, start_time, end_time, is_closed, published,
submitted (bool), submitted_status (实测恒为空串,别用),
user_submit_count (int), deadline, data.description (HTML)
```

- `submitted` / `user_submit_count` 与 `/api/activities/{id}` 的 `user_submit_count`
  **抽查 15/15 完全一致**(0 例不符),可以替代逐条详情。
- `data.description` 与详情接口的 `data.description` **文本相同**,`noNeedWords`
  关键词过滤(「无需提交」)照常可用。
- `questionnaire-list` 也带 `data.description`,但**没有 per-user 提交标志**
  (`submission_count` 是全班提交数)。问卷目前只能:待办列表判未提交 / 逐条详情补状态。
  实测只有 1 条问卷,成本可忽略。

`/api/todos` 的每条已经是: `course_id, course_name, course_code, title, type, end_time,
id, is_locked, is_student, prerequisites` —— 课程名课号都给了,不用再自己去课程表里关联。

## 3. 实测成本(15 门课、59 条截止任务,headless Edge,课程级 6 并发)

| 方案 | 每课请求 | 总请求 | 总字节 | 墙钟 |
|---|---|---|---|---|
| **B 现网深扫** `activities` + `exams` + `submitted-exams` + 逐条详情(12 并发) | 3 + 详情 | 86 | 751,353 | 3.9–5.0 s |
| **C** `homework-activities` + `questionnaire-list` + `exam-list` + `submitted-exams` | 4 | 61 | 236,941 | 2.1–3.4 s |
| **C+** 同 C,考试端点换回 `/exams`(要描述) | 4 | 61 | 274,924 | 1.7–4.2 s(中位 ~1.9 s) |

三者取到的任务条数**完全一样(59 条)**,已完成数也一样(作业 29、考试 14)。
C+ 只用多 38 KB 就换回考试描述,推荐它。

快路径(近期待办):

| 做法 | 请求 | 字节 | 墙钟 |
|---|---|---|---|
| `/api/todos` 单独 | 1 | 2,658 | 170–195 ms |
| `/api/todos` + 9 条详情(现网做法) | 10 | 49,546 | 529–990 ms |
| 逐课 `/api/courses/{id}/todos`(16 请求) | 16 | 13,813 | 0.7–2.7 s |

详情只为拿 `user_submit_count` 与 `description`:提交状态可从待办语义(未提交且未过期)
推出,描述若必须保留,建议改成"只对 `end_time` 临近 N 天的条目补详情",而不是全量补。

页面(需要先有同源文档才能 fetch):

| 落地页 | 导航耗时 |
|---|---|
| `zy-eclass/user/index#/`(现网) | 0.8–1.3 s |
| `zy-cdc/en/login` | 2.9–8.4 s |
| `zy-cdc/manifest.json`(静态 JSON) | 47–71 ms |
| `zy-cdc/api/user`(JSON,且**受鉴权保护**) | 79–88 ms |

`manifest.json` 最快,但它是静态文件、不触发 CAS 静默续期;`/api/user` 同为 80 ms 量级,
却会走鉴权过滤器,会话失效时仍能完成静默续期 —— **"既当登录探针又当落地页"**,
比现在导航到 SPA 首页省 1–8 秒。

## 4. 迁移建议

1. **先换端点(与域名无关,老站立刻生效)**:深扫改 C+ ——
   `/api/courses/{id}/homework-activities?page=1&page_size=100`、
   `/questionnaire-list`、`/exams`、`/submitted-exams`,删掉逐条详情与
   `activities`(页面/视频等噪音也没了)。`jsCollectEclass` 里那套全局 12 路信号量
   随之可以去掉(只剩课程级并发)。
2. **再换域名**:`eclassBase` 改 `https://zy-cdc.bit.edu.cn` 即可,其余不变。
   `normalize.go` 的跳转拼接 `{base}/course/{zy}/learning-activity#/` 需要按新前端路由
   核对一次(见下)。
3. **快路径减负**:`/api/todos` 已经给了课程名课号,详情只在需要描述时按需补。
4. **落地页换 `/api/user`**:省 1–8 秒,且不影响会话续期。

### 待确认

- `zy-cdc` 的 `session` cookie 有效期与空闲超时是否和 eclass 一致(老站约 24 h / 空闲 30 min,
  见 `keepalive.go`)。
- 学校是否保留 zy-eclass 并行期:目前两个域名指向同一台机器、同一份数据,切换无风险;
  若真要回退,只改 `config.go` 的 `eclassBase` + `normalize.go` 的 `eclassURL` 两处。

## 5. 纯 HTTP 采集：深扫不必开浏览器（实测）

结论：**能，而且只差一个 cookie。** 深扫可以完全脱离浏览器，在 Go 里用 `net/http`
并发打完 61 个请求。

### 凭据边界

| 问题 | 实测结论 |
|---|---|
| 需要哪些 cookie | **只要 `session` 一个**（HttpOnly，域 `zy-cdc.bit.edu.cn`，约 24 小时） |
| 需要浏览器 UA / Referer 吗 | 不需要。带 Go 默认 UA、不带 Referer 也能取到全量数据 |
| 取回的数据一致吗 | 一致。61 请求 / 274,924 字节、59 条任务，与浏览器内 fetch 逐字节相同 |
| session 过期后能纯 HTTP 续期吗 | **不能**。无 `session` 时链路是 `/api` → `zy-identity`(Keycloak CAS) → `sso.bit.edu.cn`，最终拿回登录页 HTML(200, 32,942 B) —— Keycloak 的 SSO cookie 是会话级的，浏览器关掉就没了；那段登录要在页面里做 JS 加密 + 风控参数，纯 HTTP 复刻不了 |

所以设计成：cookie 有效 → 纯 HTTP；失效 → 回落到浏览器会话（那里有自动登录/登录向导），
成功后再把新 cookie 存回来。

### 成本对比（同一台机器、同一份数据）

| 路径 | 请求 | 字节 | 墙钟 |
|---|---|---|---|
| 浏览器内深扫（起 Edge 后，JS 6 路课程并发） | 61 | 274,924 | 2.1 s |
| Edge 启动 + 导航到工作页 | — | — | 约 1.3 s |
| **纯 Go 深扫，workers=16** | 61 | 274,924 | 1.6–2.0 s（偶发 4.8 s 抖动，服务端时延主导） |
| 纯 Go 快路径 `/api/todos` | 1 | 2,658 | 0.16 s |
| 纯 Go 快路径 + 9 条详情（补描述/提交数） | 10 | 约 50 KB | 0.5–0.8 s |

并发扫描的收益集中在 8→16：workers 4 约 2.4 s、8 约 2.1 s、16 约 1.1–1.2 s（46 请求基准）、
32 再快约 10%，但服务端抖动比这点差距更大，所以取 16。

### 实现（`eclass_http.go`）

- `eclassClient`：`net/http` + 只带 `session`；`CheckRedirect` 停在第一跳 302，
  把「302/401/200 但 content-type 非 json」统一判成 `errEclassNotLoggedIn`，
  网络错误则是另一类（不该丢 cookie）。
- 会话 cookie 存进 `settings.json` 的 `eclass_cookie_enc`（DPAPI 加密，与密码同法），
  进程内再缓存一份明文；`storeEclassCookie` / `forgetEclassCookie` 会同步内存设置副本，
  避免设置页保存时把它覆盖掉。
- 深扫 = 每课 4 个端点 + 快路径 `/api/todos`；课程表取 `/api/my-courses`，
  **不再依赖延河课堂的课程列表**（延河会话过期也能扫全）。
- 落地顺序：`collectEclass` 先试纯 HTTP，`errEclassNotLoggedIn` 才回落浏览器；
  浏览器成功即 `eclassCookieFromBrowser`（CDP `Network.getCookies`）存回 cookie。
- 保温（每 10 分钟）也改成先纯 HTTP 探一次，通了就不起 Edge。

## 6. 新前端任务详情路由(实测)

老前端的 `/course/{zy}/learning-activity#/{id}`、`#/exam/{id}` 已随迁移失效(新站 404)。
当前可用路由(逐个打开核对过标题):

| 类型 | 路由 | 验证 |
|---|---|---|
| 概览 | `/{lang}/course/{zy}/home/overview` | ✅ |
| 作业 | `/{lang}/course/{zy}/homework/{id}/content` | ✅ 页面正文含作业标题;省略 `/content` 会被前端 replace 到 `/content` |
| 考试 | `/{lang}/course/{zy}/exam/{id}/content` | ✅ 同上 |
| 问卷 | `/{lang}/course/{zy}/activity/questionnaire/{id}` | ✅(自拼出这个形态,前端链接里未直接出现) |
| 页面/材料 | `/{lang}/course/{zy}/activity/{page,material}/{id}` | ✅ |
| 论坛 | `/{lang}/course/{zy}/forum/category/{catId}/content?activityId={id}` | 前端链接样本 |

`{lang}` 只能是 `en`:该部署的前端中间件只把 `en` 当语言前缀,`/zh-CN`、`/zh`、`/zh-TW`
都被当成路径段,会被改写成 `/en/zh-CN/...` 然后 404。

## 7. 已落地

- `config.go`:`eclassBase` → `https://zy-cdc.bit.edu.cn`,`eclassHome` → `/{lang}/login`
  (登录向导用),新增 `eclassWork = /api/user` 作为抓取前的工作页。
- `js.go`:`jsCollectEclass` 改方案 C+(不再有任何逐条详情请求)。
- `normalize.go`:`eclassURL` 按上表拼跳转地址。
- `browser.go` / `keepalive.go` / `loginstate.go`:抓取与保温改用 `eclassWork`。
- `eclass_http.go` / `settings.go`:纯 HTTP 采集(优先)+ 会话 cookie 持久化(DPAPI)+
  浏览器回落;`jsCollectEclass` 保留为浏览器路径。

实跑验证:`./yanhektddl.exe --fetch --deep` → 快路径 9 条,深扫 15 门课 59 条
(作业 39 / 考试 19 / 问卷 1,已完成 29 + 14),与换端点前完全一致;报告里的链接
形如 `https://zy-cdc.bit.edu.cn/en/course/22532/homework/9864/content`。

## 8. 复现方法

```powershell
# 1) 人工登录一次(会弹出可见 Edge,用的是程序自己的 browser_profile)
$env:CDC_PROBE="1"; go test -run TestEclassProbeLogin -v .

# 2) 计划级对比:B(现网)vs C+(推荐),两个域名各跑一轮
$env:CDC_PROBE="1"; go test -run TestEclassProbePlans -v .
```

脚本在 `eclass_probe_test.go`,默认被 `CDC_PROBE` 门控,不进正常测试。
