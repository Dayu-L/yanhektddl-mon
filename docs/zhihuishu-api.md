# 智慧树（在线学堂）待办/作业数据接口调研

调研对象：`https://onlineweb.zhihuishu.com/onlinestuh5`（学生首页）及其关联的作业、考试、智慧课程页面。
调研方式：在**已登录的真实 Edge 会话**中逐个接口实测（页面内 `fetch` 携带 Cookie），并对比页面自身发出的请求与响应。
调研环境：Edge 158 / Windows；已登录的学生账号（本人）；2026-11-23。
标注约定：**【实测】**＝本次真实调用并记录了响应；**【推断】**＝由前端代码或密文解密得出，未做独立调用验证；**【待补】**＝当前账号无对应数据，拿不到响应样例。
脱敏约定：账号侧标识一律写作 `<uuid>`、`<schoolId>`、`<recruitId>`、`<courseId>`、`<classId>`、`<mapUid>`；课程名、教师名、成绩等个人相关内容不落文档。

---

## 0. 结论

1. 鉴权只依赖 Cookie（CAS 单点登录），没有 Bearer token；页面内 `fetch` 直接可用。
2. 业务网关 `/gateway/t/*` 一律要求参数 `secretStr`，其算法为 **AES-128-CBC + PKCS7 + Base64**，key/iv 为编译进前端 bundle 的**常量**。两套常量已破解并复现（见 §2.1），可脱离浏览器直接构造请求。
3. 作业/考试列表用 `flag` 区分未提交（1）与已提交（2），返回项含完整 `endDate`（精确到秒），可直接作为 DDL。
4. 智慧课程（kg-* 域名）使用另一套**运行时混合加密**（RSA 包住会话密钥 + AES），密钥由页面全局 `window.labc(n)` 提供，只能在页面主世界里调用 `window.yxyz(payload, key)` 生成，无法在 Go 侧离线复现。

---

## 1. 会话与凭据

| 项 | 内容 |
| --- | --- |
| 认证形态 | CAS 登录态 Cookie，域 `.zhihuishu.com`，无 token/签名 cookie |
| 主要 Cookie | `CASTGC`、`CASLOGC`、`jt-cas`、`SERVERID`、`__snaker__id`、`gdxidpyhxdE`、`exitRecod_<uuid>` |
| 智慧课程页面额外 Cookie | `o_session_id`、`acw_tc` |
| 用户标识 | `CASLOGC` 是 JSON，其 `.uuid` 即业务 `uuid`，部分接口把它作为查询参数 `uuid=` 传递 |
| 个性化信息 | `GET https://onlineservice-api.zhihuishu.com/gateway/f/v1/login/getLoginUserInfo?time=<ms>` → `{result:{realName, headPicUrl, uuid, username}}`【实测】**但对机构登录(CAS)会话已失效,不能用来判登录,见 §1.1** |
| 登录态 | `GET https://user.zhihuishu.com/zhsuser/login/isLogin` → `{status,currentTime,msg,rt}`，`rt:true` 即已登录【2026-12 实测】 |

结论：沿用现有 Edge 专用 profile 登录一次，之后所有接口都能在页面内以 `fetch(url, {credentials:'include'})` 调通；Go 侧无需处理登录流程，只需保证 profile 已登录、会话过期时提示重登。

### 1.1 登录态探测【实测】

- 未登录时学生首页（`onlineweb.zhihuishu.com/onlinestuh5`）会被弹到统一登录
  `https://login.zhihuishu.com/?origin=zhs&service=.../gateway/f/v1/login/gologin?...`【实测】；
  登录完成后由 `service` 参数跳回学生首页。轮询期间页面在 `login.*` 域上，探测必须先按
  「当前是登录页」判掉，别在那儿发跨域请求。
- **判登录只认 `zhsuser/login/isLogin` 的 `rt`**（2026-12 起）：
  `GET https://user.zhihuishu.com/zhsuser/login/isLogin` → `{"status":200,"rt":true}`。
  实测口径（同一份「真实登录后」的 cookie 对照）：

  | 请求 | 结果 |
  | --- | --- |
  | `isLogin` + 有效 CAS cookie | `rt:true`（254 ms；热 80 ms） |
  | `isLogin` 无 cookie / 假 cookie | `rt:false` |
  | `getLoginUserInfo` + **同一份有效 CAS cookie** | `{"result":null,"code":403,"message":"未登录"}` ❌ |

  也就是说 **`getLoginUserInfo` 对「机构登录」的会话一律回未登录**（老版本曾用它判登录，
  结果就是「明明登录成功却一直等到超时」）。`isLogin` 对智慧课程域放开了 CORS
  （`Access-Control-Allow-Origin` 回显），所以页面内 `fetch` 也能用。
- **不要用课程列表判登录**：未登录 / 半登录态下 `queryStudentAICourseList` 也可能回
  HTTP 200 + 空数组。拿它当登录判据会出现两种故障：登录轮询提前判成功（还没输完密码窗口就被关掉）、
  状态显示「已登录」但课程与作业为空。课程列表只用来取数据。
- **`isLogin` 可以纯 HTTP 调**（带 cookie 即可，不需要页面）：实测 55-250 ms，
  比「开页面再 eval」快一个数量级。本程序默认走这条快路径，只有会话罐里还没有
  智慧树 cookie 时才开页面探。
- 登录页直链不要自己拼 `service`：从智慧课程域跳出去的 URL 是
  `https://login.zhihuishu.com/?source=20&service=<ai-smart-course-student-pro 域>`，
  登录完直接落在数据页（比先开学生首页少一次整页加载）。详见 §7。

---

## 2. 统一签名参数 `secretStr`

### 2.1 加密方案【实测，密文完全一致】

```
secretStr = base64( AES-128-CBC( key, iv, JSON.stringify(payload) ) )   // PKCS7 填充
```

| 接口族（域名） | key（16 字节 ASCII） | iv（16 字节 ASCII） |
| --- | --- | --- |
| `onlineservice-api.zhihuishu.com`（学生首页网关） | `7q9oko0vqb3la20r` | `1g3qqdh4jvbskb9x` |
| `studentexam-api.zhihuishu.com`、`taurusexam-api.zhihuishu.com`（作业、考试） | `onbfhdyvz8x7otrp` | `1g3qqdh4jvbskb9x` |
| `kg-ai-run.zhihuishu.com`、`kg-run-student.zhihuishu.com`（智慧课程） | 运行时密钥，见 §2.4 | — |

校验证据（左为明文，右为密钥算法复现结果，均与站点实际发出的密文逐字节相同）：

| payload | secretStr |
| --- | --- |
| `{}` | `yaVfYIJIdqrHDXsDL3vsYw==` |
| `{"status":0,"pageNo":1,"pageSize":5}` | `NEuH3llD9woD4DQgu0k6Uvp5yyo8WT84Dq5lU2iPwvgKNatePzJ+vu/4PRaNYy+K` |
| `{"status":1,"pageNo":1,"pageSize":5}` | `WfBsR9nN4rmJr8WYuVEa7gS3yO+TJHUNeLBjW3EEIZiRPdqZbDjacXj0jGbYkFAq` |

含课程参数的 payload（如 `{"recruitId":"<recruitId>"}`、`{"courseId":<courseId>,"recruitId":"<recruitId>","flag":2}`）同样验证为逐字节一致，因其取值即本人课程/开课编号，此处不列具体明文与密文。

实现见附录 A（30 行，仅用标准库 `crypto/aes`、`crypto/cipher`）。

### 2.2 请求体形态【实测两种都可用】

- 表单式（`onlineservice-api`、`studentexam-api`、`taurusexam-api`）：
  `Content-Type: application/x-www-form-urlencoded`，body = `secretStr=<urlencode(base64)>&date=<毫秒时间戳>`；`date` **可省略**，服务端不校验。
- JSON 式（智慧课程 kg-*）：`Content-Type: application/json;charset=UTF-8`，body = `{"secretStr":"<base64>","date":<毫秒时间戳>}`。

### 2.3 网关前缀 `f` 与 `t`

观察到的规律：`/gateway/f/...` 为免签（如 `getLoginUserInfo`），`/gateway/t/...` 为需 `secretStr`（缺失时服务端返回
`java.lang.RuntimeException: aes加密参数异常 … AesAbstractService.checkDecryptParam`）。**【实测】**

### 2.4 智慧课程（kg-*）的混合加密【实测】

前端取密钥与加密：

```js
const key = await window.labc(6);      // 172 字符的会话密钥串（同一会话内稳定）
const secretStr = window.yxyz(payload, key);
```

`window.yxyz` 的实现（bundle 内可见）为：用 `rsaUtil` 以 RSA 公钥加密该 key，再把结果作为 AES 密钥加密 payload。
两个函数都挂在**页面主世界的 window 上**（`window.labc`、`window.yxyz`、`window.aesUtil`、`window.rsaUtil`），
因此无法离线复现，但可在页面内直接调用。实测以 `{"courseId":"<courseId>","classId":<classId>}` 等 payload
经此路径调用 kg 接口返回 `code:200`。

页面请求另带自定义头 `XQJZXHIZ`，实测**不带也返回 200**，判定为统计/防重放用途，非必需。

### 2.5 可重放性【实测】

用上一次请求的 `secretStr`（对应 payload `{"status":1,...}`）重放：原样 `date`、换新 `date`、完全不带 `date` 三种都返回
`code:200`。即 `secretStr` **不绑定时间、不做一次性校验**，是否可复用以 payload 语义为准（同一密文只能解出同一 payload）。

---

## 3. 接口清单

统一响应包装：`onlineservice-api` 用 `{result|rt, code, message}`；作业/考试服务用 `{rt, msg, status, currentTime}`；
kg-* 用 `{code, message, data, traceId}`。

### 3.1 共享课（学生首页「共享课」卡片）

#### 课程列表【实测】

```
POST https://onlineservice-api.zhihuishu.com/gateway/t/v1/student/course/share/queryShareCourseInfo
payload: {"status":0,"pageNo":1,"pageSize":50}     # status: 0=进行中, 1=已完成
```

响应：`result.totalCount`、`result.courseOpenDtos[]`，关键字段：

| 字段 | 说明 |
| --- | --- |
| `courseId` | 课程 id（数字） |
| `recruitId` | 开课 id（数字），作业/考试接口的主键 |
| `courseName` / `teacherName` / `schoolName` | 课程名 / 教师 / 学校 |
| `progress` | 形如 `"100.0%"` |
| `courseStartTime` / `courseEndTime` | 毫秒时间戳 |
| `secret` | 40 位十六进制串，用途【待补】（推测为课程导流/跳转签名） |

实测结果：`status:0` 正常返回在学课程；`status:1` 返回 `totalCount:0`（无已完成课程）。

#### 作业考试页深链（recruitId 编码）【实测】

站点点击「作业考试」时打开的页面是：

```
https://onlineexamh5new.zhihuishu.com/stuExamWeb.html#/webExamList?recruitId=<code>
code = base64( AES-128-ECB( key="86cc793c53dc851b", PKCS7(recruitId) ) )   # 再 URL 转义
```

这个编码串接口不返回，只能自己算：拿本人 `recruitId`（如 doc 中的占位值）按上式加密后 base64，
与站点实际跳转 URL 逐字节一致【实测】。它是 AES-ECB 单块、固定密钥，与该平台的 `encrypt()`
工具函数同源，和 §2.1 的两套 CBC 密钥不同。

#### 作业列表【实测】

```
POST https://studentexam-api.zhihuishu.com/studentExam/gateway/t/v1/student/getStudentHomework
payload: {"recruitId":"<recruitId>","courseId":<courseId>,"flag":1,"pageSize":100,"pageNum":0}
```

- **类型要注意**：`recruitId` 是字符串、`courseId` 是数字（照抄站点请求）；写反了会解密失败。
- `flag=1`：未提交（待办）；`flag=2`：已提交。
- `flag=2` 响应：`rt.studentHomeworkList[]`，字段含
  `id, examId, examName, cpOrderNumber`(章节名), `endDate`(截止时间，`YYYY-MM-DD HH:MM:SS`), `startTime`,
  `state`(4=已完成), `score, totalScore, oneHundredPont, problemNum, chapterId, courseId, courseName, examUserName`。
- `flag=1` 且无待交时响应仅 `rt:{next:-1}`，**不带** `studentHomeworkList`。

#### 考试列表【实测】

```
POST https://taurusexam-api.zhihuishu.com/taurusExam/gateway/t/v1/student/getStudentFinalExam
payload: {"courseId":<courseId>,"recruitId":"<recruitId>","flag":1}     # flag 语义同上
```

响应：`rt[]`，字段含 `id, examId, examName, startTime, endDate, studentStartTime, studentEndTime, submitTime`
`state, score, totalScore, oneHundredPont, problemNum, limitTime, courseId, courseName, examUserName`。
实测 `flag=1` 返回空列表；`flag=2` 返回已完成的考试项，`endDate` 为完整到秒的时间串。

注意：该接口的 payload 必须含 `recruitId`，缺参会抛
`java.lang.NullPointerException … GatewayStudentController.getStudentFinalExam`【实测】。

#### 两个必须先知道的坑【实测】

1. **这两个网关要各自域下的会话 Cookie**。只有 `.zhihuishu.com` 的 CAS Cookie 时，课程列表能通，
   但作业/考试会返回**智慧树登录页的 HTML（HTTP 200）**。必须先真正打开一次作业考试页
   （上面那条深链）等几秒，让页面自己把 `studentexam-api` / `taurusexam-api` 的会话 Cookie 种下来。
   实现里叫「预热」（`zhsWarmUpExamHosts`）。
2. **不要在页面里 `fetch` 这两个网关**。同一会话在页面内发会得到 `TypeError: Failed to fetch`
   （风控/预检层面被拦），而在 Go 侧带同样的 Cookie 直接发 HTTP 就正常。因此共享课一律走
   Go 侧 `net/http`（Cookie 从 CDP 取，含 HttpOnly），不经过页面。

#### 未提交考试（免签备用）【实测】

```
GET https://onlineservice-api.zhihuishu.com/gateway/t/v1/student/getStudentNoCommitExam
```

响应 `rt.data[]`（当前账号为空）。免 `secretStr` 也可访问，可作为考试待办的兜底来源。

### 3.2 智慧课程（学生首页「智慧课程」卡片）

#### 课程列表【实测】

```
POST https://onlineservice-api.zhihuishu.com/gateway/t/v1/student/queryStudentAICourseList
payload: {}
```

响应 `rt[]`：`courseId`(字符串)、`classId`(数字)、`courseName`、`teacherUserName`、`className`、
`startTime`/`endTime`（`YYYY-MM-DD HH:MM:SS`）、`linkUrl`（课程页地址）、`mastery`。
实测正常返回在学智慧课程（`linkUrl` 指向 `ai-smart-course-student-pro` 域名下的课程页）。

#### 任务列表(taskList,已完整验证)【实测】

```
POST https://kg-run-student.zhihuishu.com/student/gateway/t/task/taskList
payload: {"courseId":"<courseId>","taskType":1,"taskName":"","status":0}
```

- 参数取自前端真实请求(hook `window.yxyz` 获得):`courseId`、`taskType`、`taskName`(空串)、`status`。
  **不需要** `classId`,也没有分页参数 —— 一门课一次全量返回。
- `taskType`:`1`=作业测试、`2`=考试、`3`=话题讨论。
- `status`:**`0`=未完成/进行中,`1`=已完成/已结束**(与页面 tab 一一对应)。
  `taskType=2` 实测返回 200,但当前账号无考试,列表为空(见 §5)。
- 返回 `data[]`,元素关键字段:

| 字段 | 说明 |
| --- | --- |
| `id` | 任务 id |
| `taskName` | 标题 |
| `taskDesc` | 任务描述(整段 HTML,实测单条可达 4.5 KB;`taskDescribe` 多为 `null`) |
| `taskType` / `status` | 任务类型;元素级 `status` `1`=进行中、`2`=已结束 |
| `startTime` / `endTime` | `YYYY-MM-DD HH:MM:SS`,**精确到秒**(页面上只显示「剩余 6天13小时」) |
| `examId` / `examTestId` / `examPaperId` | 作业/考试关联的试卷 id(话题讨论为 `null`) |
| `score` / `totalScore` | 成绩(未评分 `null`) |
| `taskDiscussionVO.isReply` / `isWatch` | 仅话题讨论:我是否已回复 / 已围观 |
| `courseId` / `classId` | 课程、班级 id |

实测样例:话题讨论 `status:0` 返回 19 条(进行中)、`status:1` 返回 2 条(已结束);
作业 `status:1` 返回 2 条已完成、`status:0` 为空。

**完成状态判定**:

- 作业/考试:查询侧 `status`(0/1)就是结论,直接采信。
- 话题讨论:接口的 `status` 表示讨论「进行中/已结束」,与「我是否回复」无关,
  因此用元素级 `taskDiscussionVO.isReply` 判定;已结束但未回复的仍算未完成(属于漏交)。

#### 任务汇总与考试待办(备用)【实测】

```
POST https://kg-run-student.zhihuishu.com/student/gateway/t/home/query-course-task-type
payload: {"courseId":"<courseId>","classId":<classId>}

POST https://kg-ai-run.zhihuishu.com/run/gateway/t/stu/task/v2/get-exam-todo-tasks
payload: {"courseId":"<courseId>","classId":<classId>}

POST https://kg-ai-run.zhihuishu.com/run/gateway/t/stu/task/v2/get-all-exam-todo-tasks
payload: {}   # 实测同样 200
```

- 汇总:`data:[{taskName:"作业测试",taskType:1,count:<任务数>,unfinished:<未完成数>},{taskName:"话题讨论",taskType:3,...}]`(个人数值以占位表示)。
- 考试待办:`data:[]`(当前无考试待办,元素字段【待补】)。因为 `taskList` 的 `taskType=2` 复用同一套 schema,实现里以 `taskList` 为准,这两个接口只作备用。

### 3.3 免签的提醒/通知类接口【实测，均返回空数组】

| 接口 | 用途 |
| --- | --- |
| `GET https://hike-examstu.zhihuishu.com/zhsathome/homework/findImportantReminderList?uuid=<uuid>&date=<ISO>` | 首页「重要提醒」（作业到期提醒），学生首页加载时即调用 |
| `GET https://onlineservice-api.zhihuishu.com/gateway/t/v1/student/message/message/getImportantNoticeList` | 重要通知 |
| `GET https://onlineservice-api.zhihuishu.com/gateway/t/v1/teacher/message/message/listStudentSystemMessage` | 系统消息 |

`findImportantReminderList` 是该 host 下唯一存在的 homework 相关路径；`findHomeworkList`、`queryHomeworkList`
等命名一律 404【实测】。

### 3.4 相关前端页面（DOM 兜底，不推荐）

| 页面 | 说明 |
| --- | --- |
| `https://onlineexamh5new.zhihuishu.com/stuExamWeb.html#/webExamList?recruitId=<urlencode(base64)>` | 共享课「作业考试」H5。该 `recruitId` 是开课 id 的另一套 base64 编码（课程列表接口不直接返回），不宜作为主路径 |
| `https://ai-smart-course-student-pro.zhihuishu.com/singleCourse/taskAndExam/<courseId>/<classId>?mapUid=<mapUid>` | 智慧课程「任务·作业·考试」。作业卡片节点 `.homework-test-content-item`，文本为「标题 / 开始时间 / 截止时间 / 成绩」，但**只有「11月29日 23:59」，无年份**，故接口优于 DOM |

---

## 4. 数据模型与归一（已实施）

三路数据（乐学 eclass / 智慧树共享课 / 智慧树智慧课程）都落进同一个 `Item`，
并在 `normalize.go` 的 `normalizeItem` 里抹平差异；采集出口（写 `ddl_data.json`）
与报告入口（`buildReport`，覆盖 `--from-json` 与旧快照）各过一遍，函数幂等。

| 维度 | 归一后 | 各来源原始形态 |
| --- | --- | --- |
| `end` | `YYYY-MM-DD HH:MM:SS`（北京时间） | 乐学 `2026-12-13T15:59:00Z`；智慧树 `2026-12-13 23:59:00` |
| `id` | 字符串 | 乐学数字；智慧树字符串 |
| `kind` | `homework` / `exam` / `questionnaire` / `topic` | 乐学 `homework`/`exam`/`questionnaire`；智慧树 `ai_homework`/`ai_exam`/`ai_topic` |
| `status` | `未完成` / `已完成` / `未知`，永远显式 | 乐学为空（按提交数、已提交考试列表推断）；智慧树接口直接给 |
| `url` | 可直接打开的最终地址 | 乐学为空（按 eclass 规则拼）；智慧树接口给 |
| `title` | 压缩空白、超 120 字截断加 `…` | 智慧树话题讨论的标题是整段问题 |
| `sc` | 仅乐学有意义（提交数，-1=未知），其它来源恒 `-1` | 完成状态统一由 `status` 表达 |
| `Course.Platform` | `乐学` / `智慧树` | 旧快照无该字段，归一兜底为 `乐学` |

类型中文名统一走一张表（`report.go` 的 `kindNames`）：作业 / 考试·测验 / 问卷 / 话题讨论。
历史上乐学的 `exam` 显示为「测验/习题」、智慧树为「考试」，现已合并为「考试/测验」。

课程级：`Course.EndAt` 三个来源都填（智慧树共享课给毫秒、智慧课程给北京时间字符串），
「课程开放截止时间」表用 `Platform` 列区分来源。

## 5. 待补与风险

**待补样例**：

1. `taskList` 的作业/考试「未完成」侧(`taskType=1|2`, `status=0`)非空样例。
2. 「进行中但已交」的作业出现在哪个列表(元素级 `examStatus` 取值)—— 若它仍落在 `status:0`,
   则作业/考试也不能只看查询侧 `status`,需改看 `examStatus`。
3. 是否真存在 `taskType=2` 的考试数据(当前账号无考试,只能确认接口返回 200)。
4. `get-exam-todo-tasks` / `get-all-exam-todo-tasks` 非空时的字段。
5. 共享课作业/考试的「未提交」非空样例（当前账号那门课已全部提交），仅验证了空列表形态。
6. 课程列表里的 `secret` 字段用途。
7. 共享课的 `courseEndTime` 是否应作为「课程关闭时间」展示（当前 `EndAt` 留 0，未混入报告）。

**风险**：

1. AES key/iv 取自前端 bundle 常量,平台换包即可能失效;同时需观察是否按学期轮换。
   Go 侧已把两对常量集中在 `zhihuishu.go`,解密失败会体现在「aes加密参数异常」的报错里。
2. 智慧课程的 `window.labc` / `window.yxyz` 依赖页面已加载 SDK;若改版后符号改名,
   需重新定位(`aesUtil`/`rsaUtil`/`labc2` 是同时存在的备选符号)。
3. 未验证会话过期后的行为（CAS 静默续期链是否会影响页面内 `fetch`）。
4. 共享课的两个网关带风控：依赖「预热」拿到的域名级 Cookie，若平台调整 Cookie 下发方式，
   会表现为「接口返回登录页 HTML」，日志里会明说（`looksLikeHTML` 分支）。
5. 抓取频率需克制：上述接口均为只读列表，但学生首页本身并发请求较多，
   轮询间隔不宜低于现有乐学策略。

---

## 6. 已落地实现(仓库内)

| 关注点 | 位置 |
| --- | --- |
| `secretStr` 加密（CBC）、课程/任务映射、智慧课程抓取 | `zhihuishu.go`（`aesSecret` / `collectZhihuishu` / `collectZhsAI` / `zhsItemFromTask`） |
| 共享课：ECB 编码、payload 构造、Go 侧 HTTP、预热、解析 | `zhihuishu_share.go`（`aesSecretECB` / `collectZhsShare` / `newZhsHTTP` / `zhsEnsureExamGateways`） |
| 登录态探测（纯 HTTP 优先 + 页面兜底）、登录向导第 3 步（轮询 `jsZhsLoginReady`） | `zhihuishu.go` 的 `zhsLoginStateHTTP` / `zhsProbe`，`browser.go` 的 `waitLoginZhihuishu` / `ensureZhsLogin` |
| 页面 JS（课程列表、任务列表） | `js.go` 的 `jsZhsAICourses` / `jsZhsAITasks` |
| 接入抓取主流程（阶段性、失败只自动跳过、登录后补抓） | `browser.go` 的 `tryCollect` 阶段 4 + `collectSnapshotMode` |
| 非乐学平台的任务字段（`status` / `url`）与数据源标识 | `types.go` 的 `Item` / `Row.Platform` / `platformOf`、`report.go` 的 `buildReport` |
| 速查页数据源标签与筛选 | `server.go` 的 `jrow`、`web/dashboard.html` 的 `platTag` / `renderFilters` / `filterData` |
| 单元测试（密钥向量、字段映射、报告行为、未登录判定） | `zhihuishu_test.go` / `zhihuishu_share_test.go` |

---

## 7. 登录与探测提速（实测数据与约束）

目标：把「智慧树这一段」（判登录 → 等人工登录 → 共享课 → 智慧课程）从 10-20 秒压到 3-4 秒。
实测环境：本机 Edge 159 headless、临时 profile，2026-12。

| 动作 | 冷 profile | 热 profile |
| --- | --- | --- |
| `openBrowser`（含清锁 + 冷启） | 2.3 s | — |
| `navigate` 学生首页（会跳登录页） | 6.47 s | 2.20 s |
| `navigate` 智慧课程域 | 4.44 s | 1.87 s，**等 load 时有一次 20.4 s** |
| `navigate` 登录页（等 load） | 2.79 s | — |
| 同上但**只发 `Page.navigate` 不等 load** | 57 ms 发出，0.10 s 起可执行 JS | 0.11 s |
| Go `getLoginUserInfo`（会话罐里的 cookie） | 205 ms | **55-70 ms** |
| `Storage.getCookies` / `Storage.getCookies`（带 `urls`） | ~0-5 ms | — |

### 7.1 结论（已落地）

1. **判登录不必开页面**：会话罐里有 `zhihuishu.com` 的 cookie 时，Go 侧直接打
   `zhsuser/login/isLogin`（55-250 ms，看 `rt`）。罐里没凭据（首次运行/升级后）才开页面探一次，
   探完把整罐 cookie 收进来，之后一直走快路径。
2. **登录直链 + `service` 指回数据页**：`login.zhihuishu.com/?source=20&service=<ai 域>`。
   这串参数不是猜的 —— 未登录时智慧课程域自己跳出去的 URL 就是它（实测逐字一致）。
   登录完直接落在数据页，省掉「学生首页 → 再跳数据页」的整页加载；
   轮询时页面已经在智慧树域就不要再导航（会把用户输了一半的账号刷掉）。
3. **导航不等 load**：`chromedp.Navigate` 内部是
   `Page.navigate + 等 loadEventFired`，SPA 上又慢又不可靠（上面那个 20.4 s）。
   改成只发 `Page.navigate`，用「导航前埋在旧文档里的标记是否还在」判断新文档就绪，
   实测 0.1-0.5 s。
4. **登录轮询 800 ms**：一次探测就是一次 `fetch`（120-180 ms），间隔从 3 s 降到
   800 ms 后，扫完码最多再等 0.8 s。重开页面的判据按「连续 10 秒取不到上下文」算，
   不能按次数（登录成功后的整页跳转期间 eval 必然连续失败）。
5. **预热先试真实请求**：`studentexam-api` / `taurusexam-api` 的会话 cookie 通常还在，
   先用一次真实 POST 试通（~60 ms），通了就完全不碰页面；不通才打开「作业考试」页，
   并以「请求真的能通」为准轮询（150 ms 间隔，上限 6 s）。原来是打开页面后固定
   `Sleep(4s)`。两个网关要分别验，只看一个会丢另一边的考试。
6. **共享课预热与智慧课程并行**：预热要占一个页面，而智慧课程必须在数据页
   （签名 SDK 在页面主世界），所以另开一个标签页专门预热 —— `chromedp.NewContext`
   的**父上下文必须是浏览器上下文**（`s.tab`），传 allocator 会新起一个浏览器进程
   （报 “chrome failed to start”）。可见窗口下不开新标签页，退回串行。
7. **桌面模式浏览器空闲复用 120 s**：连点两次刷新省掉 2 秒冷启；命令行不缓存
   （进程退出后残留的 Edge 会一直占着 profile 锁）。

### 7.2 踩过的坑

- **别再用 `getLoginUserInfo` 判登录**：它对机构登录的有效会话也回
  HTTP 200 + `code:403` + `result:null`（2026-12 实测），线上表现为「登录成功后窗口一直等到
  120 秒超时」。改用 `zhsuser/login/isLogin` 的 `rt`。两个接口都是 HTTP 200，
  所以状态码永远不是判据。
- **会话 cookie 关窗即丢**：`CASTGC`/`CASLOGC` 都是 session cookie，浏览器一关就没了；
  而罐里那份还在有效期。所以每轮采集要先 `captureCookiesFromBrowser`(浏览器→罐)
  再 `seedBrowserCookies`(罐→浏览器),否则会出现「探测说已登录、抓取却 401」这种
  自相矛盾的状态,用户被反复要求登录。
- `Network.getCookies` **不带 `urls`** 时只返回「当前页面能看到的」cookie：页面在
  `about:blank` 时返回 0 个，`sso`/`keycloak`/智慧树那几层全丢。整罐 cookie 要用
  `Storage.getCookies`（`captureCookiesFromBrowser` / `newZhsHTTP` 已改）。
- 浏览器里的会话 cookie 没有过期时间,存进罐时给了 7 天合成期限。
  所以每轮采集开始前都要先 `captureCookiesFromBrowser`(只读 Cookie,不开页面,~5 ms)
  把期限往后展,否则「超过 7 天没用过」会把有效会话误判成失效。
- **登录轮询不能只看页面**:扫码/新窗口登录完成后 cookie 已经生效,但当前标签页
  可能还停在 `login.zhihuishu.com`(跨域 fetch 不通,页面探测只会一直回 `login-page`),
  或者登录根本是在另一个标签页里完成的。线上表现为「登录完了但窗口一直等到 120 秒超时」。
  现在的做法是两条判据并行:页面探测 + 「只读收 cookie → 纯 HTTP 问一次」(75 ms),
  并每 15 秒往 `server.log` 与设置页打一行进度。
- 轮询里的 eval 用 5 秒超时而不是 60 秒:登录页弹原生对话框(alert/confirm)时
  `Runtime.evaluate` 会一直挂到对话框被关掉。

---

## 附录 A：`secretStr` 的 Go 复现

```go
func aesSecret(payload string, key, iv string) string {
	pt := []byte(payload)
	pad := aes.BlockSize - len(pt)%aes.BlockSize
	for i := 0; i < pad; i++ {
		pt = append(pt, byte(pad))
	}
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return ""
	}
	ct := make([]byte, len(pt))
	cipher.NewCBCEncrypter(block, []byte(iv)).CryptBlocks(ct, pt)
	return base64.StdEncoding.EncodeToString(ct)
}

// 学生首页网关
secret := aesSecret(`{"status":0,"pageNo":1,"pageSize":50}`, "7q9oko0vqb3la20r", "1g3qqdh4jvbskb9x")
// 作业/考试
secret = aesSecret(`{"courseId":<courseId>,"recruitId":"<recruitId>","flag":1}`, "onbfhdyvz8x7otrp", "1g3qqdh4jvbskb9x")
// 作业考试页深链里的 recruitId（ECB，注意没有 IV）
code := base64.StdEncoding.EncodeToString(aesECB([]byte("<recruitId>"), []byte("86cc793c53dc851b")))
```

首次写实现时，用 `{}` → `yaVfYIJIdqrHDXsDL3vsYw==` 这条断言做单元测试即可锁定密钥与填充正确。

## 附录 B：调研手法（可复现）

1. 在已登录页面里用 `fetch` 逐个试探接口；`/gateway/t/` 缺 `secretStr` 时的报错信息可直接定位签名要求。
2. **主世界注入**：从扩展/隔离环境无法访问页面 `window`，通过 `document.createElement('script')` 注入代码即可在页面主世界执行；回传结果写到 `document.documentElement.dataset`，再从外部读取。
3. **钩住 `CryptoJS.AES.encrypt`**：包装该函数记录 `(key, iv, 明文, 密文)`，再点一下页面上的标签（如「已提交」），即可拿到该接口族真实使用的 key/iv 与明文格式。
4. **密文即证据**：拿到 key/iv 后，反向 AES 解密页面实际发出的 `secretStr`，可直接读出完整 payload 结构，无需猜测参数名。
5. 页面自带的埋点（`collector.zhihuishu.com/public/jsonp/collect`）会把请求参数明文写进 URL，可作为参数形态的旁证。
