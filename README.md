# Hustorbit 后端

## 本地启动

使用 Go 1.26。首次运行会创建 SQLite 数据库并执行内置的 SQL 迁移。

```sh
HOST=127.0.0.1 go run .
```

可通过注册接口创建账号，也可以运行 `go run . create-user demo` 预建演示账号。昵称为 2–20 个字符，英文大小写按同一昵称处理。密码至少 6 个字符，受 bcrypt 限制最多 72 字节。

默认监听 `8080`，数据保存在 `data/hustorbit.db`，可用 `DATABASE_PATH` 指定位置。部署时设置 `APP_ENV=production` 和至少 32 字节的随机 `JWT_SECRET`。开发环境未配置密钥时会在启动时生成临时密钥，重启后需重新登录。需要跨重启保留 JWT 时使用同一个 `JWT_SECRET`。

## 部署

当前生产环境部署在 `https://8.148.13.142/hustorbit/`：systemd 服务 `hustorbit.service` 运行在 `127.0.0.1:8791`，Nginx 将 `/hustorbit/api/` 反代到后端 `/api/`；发布目录为 `/opt/hustorbit/current`，数据库为 `/var/lib/hustorbit/hustorbit.db`。服务器不安装 Go，Linux 二进制在本地用 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build` 构建后上传。完整构建、发布和回滚步骤见产品仓库 `README.md` 的「当前生产部署」。

## 前后端联调

将 `hustorbit`、`hustorbit-backend` 和 `hustorbit-data` 放在同一目录。先在后端目录导入数据并启动服务。

```sh
go run . import-competitions --source-commit "$(git -C ../hustorbit-data rev-parse HEAD)" ../hustorbit-data/data/competitions
go run . import-academic ../hustorbit-data/data/academic/bundle.json
HOST=127.0.0.1 go run .
```

在另一个终端启动前端。

```sh
cd ../hustorbit
pnpm install --frozen-lockfile
pnpm dev --host 127.0.0.1 --strictPort
```

浏览器打开 [Hustorbit](http://127.0.0.1:5173/)，可从公开竞赛页开始，或注册后进入工作区。Vite 默认把 `/api` 代理到 `127.0.0.1:8080`，开发及构建预览均可通过 `HUSTORBIT_API_TARGET` 指定后端。正式部署时会从同一个站点读取前端构建文件和 `/api`，并为前端应用路由启用 SPA 回退。

本地检查可在后端运行 `go test ./...` 和 `go vet ./...`，在前端运行 `pnpm test`、`pnpm typecheck` 和 `pnpm build`。冰岩和 AI 的配置见对应章节。

## 接口

| 方法和路径 | 行为 |
| --- | --- |
| `GET /healthz` | 检查服务是否启动 |
| `GET /api/v1/ping` | 检查 API 路由 |
| `POST /api/v1/auth/register` | 接收 `{"nickname":"demo","password":"..."}`，返回 `201` 和 `{token, account}` |
| `POST /api/v1/auth/login` | 接收相同字段，返回 `200` 和 `{token, account}` |
| `GET /api/v1/me` | 返回账号、角色、画像、冰岩绑定状态、AI 同意和个性化设置。未建立画像时 `profile` 为 `null` |
| `PUT /api/v1/profile` | 创建或完整替换当前账号画像，返回 `version` 和字段信息 `meta`。提交可选的 `profileVersion` 可检测并发更新 |
| `POST /api/v1/profile/fields/:field/revert` | 恢复某项偏好此前的值，并返回更新后的画像 |
| `PUT /api/v1/profile/personalization` | 更新个性化推荐与 AI 上下文开关 |
| `GET /api/v1/content/competitions` | 查看公开竞赛 |
| `GET /api/v1/content/competitions/:id` | 查看赛事详情和官方来源 |
| `GET /api/v1/content/curricula/:college` | 查看已发布培养方案 |
| `GET /api/v1/content/policies/:college` | 查看已发布推免口径 |

注册和登录签发 7 天有效的 JWT。个人接口使用 `Authorization: Bearer <token>`。前端通过同域 `/api` 访问，开发时可配置前端代理。JSON 写入使用 `Content-Type: application/json`。错误为 `{error: {code, message, details?, requestId}}`。

画像写入示例

```json
{
  "college": "计算机科学与技术学院",
  "major": "计算机科学与技术",
  "enrollmentYear": 2025,
  "grade": "大二",
  "targetCohort": 2029,
  "interests": ["数据分析", "算法"],
  "competitionExperience": "参加过校内程序设计竞赛",
  "weeklyHours": 5,
  "teamPreference": "愿意组队",
  "improveCourses": ["数据结构"],
  "target": 87,
  "recommendationIntent": true
}
```

`college`、`major`、`enrollmentYear`、`grade` 和 `targetCohort` 是必填项。完整替换时省略的可选字段会清除旧值，数据库会保留覆盖前的画像版本。旧画像缺少必填信息时，新接口返回 `profile: null`，由用户重新确认。

后续迁移按序号新增到 `internal/store/migrations/`。迁移和执行记录在同一事务提交。契约迁移保留已有账号和密码哈希，补发稳定的账号 ID。旧账号的 `createdAt` 回填为迁移时间。已迁移账号可以继续用原有昵称和密码登录，注册使用新约束。

## 竞赛数据

公开数据由 [hustorbit-data](https://github.com/Terrified-of-Logic/hustorbit-data) 的 `data/competitions/` 维护。每份 JSON 对应一届赛事。赛事跨届共用 `competition_id`，API 详情用 `edition_id` 查询。

在后端目录运行以下命令。假设数据仓库的对应版本已检出在同级目录。

```sh
data_commit="$(git -C ../hustorbit-data rev-parse HEAD)"
go run . import-competitions --dry-run --source-commit "$data_commit" ../hustorbit-data/data/competitions
go run . import-competitions --source-commit "$data_commit" ../hustorbit-data/data/competitions
```

预览返回每届的 `new`、`update`、`withdraw` 或 `unchanged`，并列出对应版本号。首次预览可在数据库文件尚不存在时运行。正式导入先验证所有文件，再在同一事务发布，保留旧修订。缺席的赛事维持上次状态，下线请显式设为 `withdrawn`。命令可省略 `--source-commit` 来导入本地试验数据。注明 commit 时请使用该 commit 对应的完整赛事目录，重复导入同一个 commit 会保持库里的当前版本。

| 方法和路径 | 行为 |
| --- | --- |
| `GET /api/v1/competitions` | 赛事分组列表。支持 `status`、`direction`、`grade`、`level`、`teamMode`、`recognition`、`q` 和 `cursor`。返回 `asOf`、`groups` 和 `nextCursor`。 |
| `GET /api/v1/competitions/:id` | 赛事详情，含官方节点、来源和往届战绩。路径 ID 使用 `edition_id`。未知及下线届次返回 `404`。 |

分组使用 OpenAPI 的 `open`、`upcoming`、`unannounced`、`closed`。未核实或冲突窗口进入 `unannounced`。自然日按北京时间处理，精确时刻通过 `deadlineTime` 返回，日期级截止的该字段为 `null`。晋级窗口不改变报名入口的分组。组队方式缺证据时 `teamModeKnown` 为 `false`，组队筛选跳过这些记录。认定规则交付前，只有 `recognition=unverified` 匹配。

JSON 数据可选补充 `edition_year`、`category`、`eligible_grades`、`event_start`、`event_end` 和 `prep_weeks`。缺少 `edition_year` 时从届次名称或 ID 读取年份。已核实学院认定且尚未核实具体届次的赛事可省略年份，公开接口返回 `edition: 0`。这类记录保留原文来源，报名状态依据已核验的报名窗口。OpenAPI 的级别枚举覆盖国家级、省级和校级。

本批接口对应 [前端 OpenAPI](https://github.com/Terrified-of-Logic/hustorbit/blob/main/docs/openapi.yaml)。

## 收藏与备赛计划

以下接口使用 `Authorization: Bearer <token>`。路径里的 `id` 和 `competitionId` 都是竞赛详情返回的届次 ID。

| 方法和路径 | 行为 |
| --- | --- |
| `GET /api/v1/favorites` | 返回当前账号收藏的赛事，`items` 使用竞赛列表的字段格式。 |
| `POST /api/v1/favorites/competitions/:id` | 收藏该届赛事，重复收藏仍返回 `204`。 |
| `DELETE /api/v1/favorites/competitions/:id` | 取消收藏，成功返回 `204`。个人备赛任务可继续访问。 |
| `GET /api/v1/plans/:competitionId` | 查看官方节点、个人任务和计划假设。赛事存在但尚未保存计划时返回空任务列表。 |
| `PUT /api/v1/plans/:competitionId/tasks` | 完整替换个人任务，返回最新计划。传 `{"tasks":[]}` 可清空。 |
| `POST /api/v1/plans/:competitionId/acknowledge` | 确认当前官方版本，清除待确认标记，返回 `204`。同一版本可重复确认。 |

任务必填 `id`、`title` 和 `done`，可选 `dueDate` 和 `affectedBy`。`dueDate` 使用 `YYYY-MM-DD`。可用 `affectedBy` 把任务关联到本届官方节点的 `id`。同一个任务回传 `affectedBy: null` 时保留既有的关联。前端仍通过 `packages/rules` 生成建议任务，再调用保存接口。

首次保存任务时，以当时已发布的赛事版本为基准。此后只有官方节点变动时，对应节点的 `changed` 才会置为 `true`，已关联任务通过 `affectedBy` 显示受影响的节点。被撤下的节点保留提示直到确认。任务保存和官方变更确认是两个操作，任务日期和完成状态由学生编辑。

## 学业试点

从 [hustorbit-data](https://github.com/Terrified-of-Logic/hustorbit-data) 获取培养方案 JSON，在后端目录校验和导入。

```sh
go run . import-academic --dry-run ../hustorbit-data/data/academic/bundle.json
go run . import-academic ../hustorbit-data/data/academic/bundle.json
```

`--dry-run` 只校验输入文件并输出数据条数。正式导入校验整份文件，再在一个 SQLite 事务按 ID 写入。重复导入相同内容时跳过更新。同一 ID 的新内容完整替换已有记录，未出现在文件中的 ID 保留。试点涵盖物理学院物理学普通班 **2026 级培养方案**与学院 **2027 届推免学业口径**。两者分别按入学年份、毕业届别查询。方案详情附原始 PDF 的页码和 SHA-256，学业口径附官方网页条款。

v2 合并包包含长学制、选修子组和课外学分要求。待审核方案可以导入供校核，学生查询只展示已发布版本。旧版 v1 数据包仍可导入。

### 培养方案 JSON

文件外层包含 `schemaVersion`、`curricula` 和 `policies`。只导入培养方案时用 `"policies": []`。沿用物理学试点的身份、模块、来源和说明字段。现有 `schemaVersion: 1` 可直接导入，学期仍按 1–8 校验。需要新增字段时使用 `schemaVersion: 2`，可参考 [五年制测试样例](internal/academic/testdata/five-year.json)。

| v2 字段 | 含义 |
| --- | --- |
| `durationYears` | 方案学制，必填正整数。课程和实践学期按学制校验，五年制支持第 1–10 学期。可用 `semester` 和 `semesterEnd` 表示包含两端的学期范围。 |
| `creditRequirements` | 可选。`inClassMinCredits`、`extracurricularRequiredMinCredits`、`extracurricularElectiveMinCredits` 分别记录课内、课外必修和课外选修门槛，彼此独立。至少填写一个已知门槛。未知时省略该门槛，来源明确为零时填写 `0`。可附 `sourcePages`。 |
| `electiveGroups[].conditions` | 可选。每项沿用选修组结构，可继续嵌套。同组的子条件须同时满足，子条件学分计入父组。例如 8 学分通识选修中的 2 学分美育，父组写 `minCredits: 8`，子条件写 `minCredits: 2`。 |
| `minCourses`、`scope` | 选修组和子条件可记录最低门数及原文规定的可选课程范围。每个子条件至少有一个正数门槛，并通过 `options` 引用课程代码，或用 `"options": []` 配合 `scope` 记录未枚举的范围。选修组和子条件 ID 在同一方案内唯一。 |

`creditRequirements` 是毕业门槛，`modules` 记录模块门槛。选修组与实践可以细化模块要求，计算模块或课内合计时应避免重复计入。列表可返回 `durationYears`，详情还会返回完整的学分要求和选修条件。

接口均使用 Bearer JWT。

| 路径 | 行为 |
| --- | --- |
| `GET /api/v1/curricula`、`GET /api/v1/curricula/:id` | 按 `college`、`major`、`enrollmentYear`、`direction` 查候选和详情，列表的 `selected` 表示当前账号选择。 |
| `POST /api/v1/curricula/select` | 用 `{"curriculumId":"..."}` 保存选择，返回 `204`。 |
| `GET /api/v1/academic/policies`、`GET /api/v1/academic/policies/general` | 查询学院和届别的学业口径，或查询通用估算口径。指定学院和届别且缺核验条款时返回 `unverified`。 |
| `GET` / `POST /api/v1/grades`、`PUT` / `DELETE /api/v1/grades/:id` | 查询和维护个人成绩，重修可保存为独立记录。 |
| `GET` / `POST /api/v1/scenarios`、`PUT` / `DELETE /api/v1/scenarios/:id` | 查询和维护个人推演场景。预期分数按所选课程 ID 保存。 |

成绩新增、实际修改和删除会在同一事务标记可能受影响的推演场景。通用估算视当前账号的成绩为基线。学院口径只在已核验学年范围、已确认画像及成绩学期能确定排除时跳过该场景；若成绩已关联场景中的课程，则仍标记。相同内容的成绩覆盖保持原状态。用户重新保存场景即确认使用当前基线，清除 `stale`。加权结果和学分进度由前端 `packages/rules` 计算。

成绩 CSV 导入使用 `POST /api/v1/grades/import/preview` 和 `POST /api/v1/grades/import/commit`。请求体为 `{"csv":"…"}`，必填列为 `name,term,score,credits`，可选列为 `courseId,courseCode,category,retake`。提交时重新比对，重复项跳过，存在冲突或缺失字段时整批保留原状态。

## 冰岩与课程

启用冰岩绑定需设置 `BINGYAN_ENCRYPTION_KEY`，它是 **32 字节随机密钥的标准 Base64 编码**，可用 `openssl rand -base64 32` 生成。请在部署配置中持久保存同一个值，服务用它加密每位用户的 API Key。`BINGYAN_BASE_URL` 默认使用 `https://open-api.bingyan.net`。本地测试可指向回环地址。

- `POST /api/v1/bingyan/connect` 接收 `{"apiKey":"..."}`，用冰岩 `GET /v1/me` 校验后以 AES-256-GCM 保存；响应与 `GET /api/v1/me` 只返回连接状态和脱敏 Key。
- `DELETE /api/v1/bingyan/connect` 解除绑定并清理该连接的缓存、限流状态和课程索引。个人成绩和主动确认的学分可在重新连接后继续使用。
- `GET /api/v1/bingyan/*` 提供 OpenAPI 中列出的 12 条固定透传路由。成功响应保留上游字段，限流时依据 `Retry-After` 退避，旧缓存可用于临时降级。课表、已修和热点缓存有效期 15 分钟，课程与 Wiki 缓存有效期 24 小时，均按用户和绑定版本隔离。`/bingyan/me` 实时读取；上游 Key 失效时返回 `binding.status: expired`。
- `GET /api/v1/courses` 汇总同步学期的课表、已修课程及学分状态。课表中的自定义课程和日程独立展示。指定 `termId` 可切换到已同步的其他学期。
- `GET /api/v1/courses/:courseId/materials` 和 `/evaluation` 提供 1037wiki 原资料链接和评价摘要。原平台的匿名显示名会保留。
- `GET /api/v1/courses/:courseId/credits` 返回成绩记录、培养方案和课程库可用的候选学分。同名或多候选场景需要核对。课程库学分在明确确认后生效，使用 `POST /api/v1/courses/:courseId/credits/confirm` 提交 `{"value":3,"source":"catalog"}`。

本节接口均使用 Hustorbit Bearer JWT；冰岩个人 API Key 只在绑定时提交。调用范围由个人 Key 的实际权限决定。 [冰岩官方 OpenAPI](https://open.bingyan.net/docs/openapi.yaml)

## AI 授权与 Agent

Agent 从 Go 后端调用 OpenCode Go 的 `deepseek-v4.1-flash`。首次在服务端配置时运行以下命令，再把自己的 Key 填入 `config/ai.local.json`。可用 `AI_CONFIG_PATH` 指向其他私有配置文件。默认文件路径已加入 Git 忽略规则。AI 配置省略时，授权接口仍可用，对话接口返回 `503 AI_UNAVAILABLE`。

```sh
install -m 600 config/ai.example.json config/ai.local.json
```

配置文件支持 `apiKey` 和可选的 `endpoint`。默认使用 OpenCode Go 的 `https://opencode.ai/inference/go/openai/v1/chat/completions`。OpenCode Go 面向编码 Agent，Hustorbit 的学业与竞赛问答能否使用具体订阅取决于上游接受情况。DeepSeek V4.1 Flash 需要按供应商工作区设置启用 Global 模型区域。 [OpenCode Go](https://opencode.ai/docs/console/go/)

以下路由使用 Hustorbit Bearer JWT。

| 路径 | 行为 |
| --- | --- |
| `GET /api/v1/ai/consent` | 读取画像、课程、成绩与课表摘要权限，以及画像提取和自动应用开关。画像相关三项默认开启，其余摘要默认关闭。`GET /api/v1/me` 同步返回这些值。 |
| `PUT /api/v1/ai/consent` | 提交四项上下文授权。可同时提交 `extractProfile`、`autoApplyProfile` 和 `personalization`。省略的可选开关沿用已有值。 |
| `POST /api/v1/ai/chat` | 提交 `{"message":"物理学院 2027 届的推免学业口径是什么？"}`，可选 `sessionId`、`messageId`、`academic` 和兼容用的 `history`。回答、来源、`historyProof` 及本次生成的场景或备赛草稿随响应返回。同一会话的问答由服务端保存，重试同一消息时复用 `messageId` 可避免重复入队。 |
| `GET /api/v1/ai/sessions` | 返回当前账号的会话列表 `{"items":[...]}`，按最近活动排序，含 `sessionId`、`title`、`turns`、`createdAt` 和 `updatedAt`。 |
| `GET /api/v1/ai/sessions/:sessionId` | 返回该会话保存的问答、来源和消息时间，最多 200 轮。 |
| `DELETE /api/v1/ai/sessions/:sessionId` | 删除该会话的问答、提取任务和候选，返回 `204`。`DELETE /api/v1/ai/chat/:sessionId` 保留为同一操作。 |

`POST /api/v1/ai/chat` 默认返回完整 JSON。发送 `Accept: application/x-ndjson` 可启用流式回复，每行是一个 JSON 事件。反向代理应关闭该接口的响应缓冲。

- `delta` 的 `text` 追加到当前回答，`reset` 清空当前临时文本，供模型转入工具查询时使用。
- `done` 的 `result` 与完整 JSON 响应格式一致，包含已保存的最终回答。客户端用它替换临时内容。
- 首段发出前的错误使用原有 HTTP 状态码。开始输出后，`error` 事件携带 `status`、`code` 和 `message`。连接关闭时若未收到 `done`，客户端应将本轮视为未完成。

消息正文会发给模型。公共工具可以查竞赛、学院认定及已发布推免条款，也可以依据赛事已核验且尚未到期的节点生成备赛草稿。个人工具按当前授权提供摘要；`get_user_info` 读取昵称、角色和冰岩连接状态，并在画像授权时附带学院、专业、入学年份、目标届别、年级、兴趣、目标和每周投入，未授权字段不会返回。开启成绩摘要后可查学业页算出的实际加权，再开启课程摘要可做指定在修课的分数推演。`get_course_summary` 合并手动课程与冰岩课程；未连接冰岩时仍能读取手动课程，但不包含课表和考试日期。培养方案缺口和目标所需均分还需要画像授权。关闭 `personalization` 后只开放公共工具。

同一 `sessionId` 的问答由服务端保存，后续请求自动重放最近 10 轮，不再依赖页面带回完整上下文。模型只重放当前授权版本下记录的轮次；授权变更后旧上下文不再用于模型请求。旧页面仍可携带最多两轮已签名问答，作为迁移前的兼容回退。签名与账号、会话和授权版本绑定。检测到授权变更时停止输出，返回 `AI_CONSENT_CHANGED`（状态码 409）。

草稿在页面预览，由用户确认后调用保存接口。推演通过 `POST /api/v1/scenarios` 创建，可传草稿 ID 作为 `requestId`，重复确认返回同一条记录。备赛通过 `POST /api/v1/plans/:competitionId/tasks` 追加 `{version, tasks}`，保留原任务，将赛事加入个人计划，重复任务 ID 不重复添加。赛事版本变更后要求重新核对。

### 异步画像候选

对话成功后，开启画像提取的用户消息进入 SQLite 队列。后台用同一模型提取兴趣、每周投入、组队偏好、想提升的课程、加权目标和推免意向。启用自动应用时，明确的长期偏好可填入空白字段或更新此前自动填写的值。手填或确认过的字段、本周临时投入以及指代不清的陈述进入待核对列表。自动填写的字段在 `meta` 标记 `automatic: true`，可通过原有接口恢复成上一版本。

任务支持过期租约恢复和有限重试，结束后清理待提取正文。关闭画像提取会清理该账号的任务和候选。迁移时保留已保存的授权，曾使用候选确认的账号可自行开启自动应用。

画像提取支持追加、移除和替换。

| 路径 | 行为 |
| --- | --- |
| `GET /api/v1/profile/candidates` | 返回 `{"items":[...],"clarifications":[...],"weeklyHours":n}`。传入 `afterVersion` 后，画像版本较新时同时返回 `profile`。候选包含 `id`、`field`、`op`（`add`、`remove`、`set`）、`scope`（`profile`、`week`）、`value`（接受后的值）、`delta`（消息点名的内容）、`previous`（接受前的值）、`source`、`createdAt`、`sourceMessageId` 和 `baseProfileVersion`。`add` 和 `remove` 只用于兴趣和想提升的课程；单值字段只有 `set`。`clarifications` 是提取器指代不清时留下的问题和可能涉及的字段，不生成候选。`weeklyHours` 是本周生效的每周投入。 |
| `POST /api/v1/profile/candidates/:id/accept` | 确认单项候选并返回正式画像。`scope: profile` 的候选要过字段版本校验：字段在入队后已改动时返回 `409 PROFILE_CANDIDATE_CONFLICT`，尚未填写基础画像时返回 `409 PROFILE_REQUIRED`，确认后的字段在 `meta` 中标为 `source: ai`。`scope: week` 的候选只写 `profile_week_hours` 里本周的投入，不改长期画像，也不需要基础画像。 |
| `DELETE /api/v1/profile/candidates/:id` | 拒绝待确认候选，返回 `204`。 |
| `DELETE /api/v1/profile/clarifications/:id` | 关掉一条澄清问题，返回 `204`。 |

「这周只能拿两小时」生成 `scope: week` 的候选，确认后只影响本周的排序、备赛计划和 Agent 摘要里的每周投入；「以后不做数模了」生成 `interests` 的 `remove` 候选；「对，改成两小时」这种没说清哪一项的说法进 `clarifications`。

### 共享排序规则

`internal/recommend` 是比赛排序的唯一来源，`/home` 的卡片、`/competitions` 列表和 `/competitions/:id` 详情都走它。开启个性化时每个条目带 `eligible`、`fit`、`reason` 和 `unknowns`；关闭个性化时这些字段不出现，列表按报名截止时间排序。

- **标签归一**：`HPC`、`超算`、`高性能计算` 归到同一个标签；其余按 NFKC、小写、去空白归一化后比较，完全相同记 1.0，互相包含记 0.9，否则取最长公共子序列的 Dice 系数，低于 0.6 不算命中；单字或超过 64 个字符的标签只接受完全相同。
- **资格**：只有官方年级不符才过滤，条目带 `eligible: false` 和理由留在列表里；目录里没核实的内容进 `unknowns`，按中性分计入。
- **权重**：兴趣 0.45、学院推免认定 0.20、组队方式 0.10、时间可行性 0.25。推免意向为真时认定升到 0.35、兴趣降到 0.40；为假时认定降到 0.05、组队升到 0.15；未填写时按默认值。
- **软排序**：组队偏好和每周投入只加减分，不做过滤。
- **理由**：一句人话，先说匹配再说冲突，例如「匹配超算兴趣，但你偏好单人，这场需要组队」。

### 管理后台与学生工作区

注册账号默认为学生。首次授权时，在后端根目录使用与服务一致的 SQLite 路径和已注册的昵称，执行：

```bash
DATABASE_PATH=/path/to/hustorbit.db go run . set-role '已注册昵称' admin
```

授权后重新登录，访问新版前端的 `/app/admin`。受限的内容运营角色使用 `operator`。运行中的服务继续用相同的数据库和已有密钥。

- `operator` 和 `admin` 可通过 `GET /api/v1/admin/overview` 查看站点汇总、待办、30 天北京时间趋势与已发布比赛收藏排行。按当前保留记录计数，不代表实际报名或访问量。可管理比赛、培养方案、推免口径与学生线索，批量导入先预览再生成草稿。发布时核对草稿版本。公开内容维护流程在数据仓库 `data/UPDATE.md`。
- 仅 `admin` 可以回滚、查看账号审计、通过 `GET /api/v1/admin/users` 分页检索用户（`q`、`role`、`status`、`page`、`pageSize`）或 `PATCH /api/v1/admin/users/:id` 调整其他账号。提交当前 `version` 和 `role` 或 `disabled` 其中一项，冲突时刷新列表重试。停用不删除数据，角色或状态变更会撤销旧会话。后台不返回密码、个人成绩、绑定凭据和对话正文。

`/home` 聚合比赛、待办、热点和学分进度。首页按在修课程独立加载资料，手动课使用 `GET /api/v1/courses/:courseId/materials?source=manual`，仅查询当前账号保存的课程。每次并发最多 3 门，单门每页 20 条，不足 5 条候选时最多查 3 页。按 `matchScore`、下载量、更新时间降序展示每门前 3 条，完整列表可继续翻页。学生账号的日程、手动课程、难度、推演、通知偏好和队伍存入同一个 SQLite 数据库。关闭冰岩连接后仍可手动使用课程。AI 对话按会话保存在后端，未确认草稿留在页面中；后端保存用户确认的场景及备赛任务，并管理经授权的画像提取任务与候选。

`cards` 里的比赛卡片在开启个性化时带 `fit`、`reason` 和 `unknowns`，取前 4 张；关闭个性化时卡片不带这些字段，按报名截止时间排序。
