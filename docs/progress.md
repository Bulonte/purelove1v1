# 开发进度

## 2026-12-26 · v0.1.0 单机版

- M1–M5 完成：单机 Web、三角色切换、浏览器保存、故事/回应、互选、同版双确认、私聊、相处说明、退出和屏蔽。
- 旧版领域规则 15 项与 storage 检查 8 项通过。
- M6 人工体验者验证未执行。

## 2026-12-26 · v0.2.0 多账号架构

- 增加 Express 同源服务、MySQL 8 schema、mysql2 pool、bcrypt 密码哈希、服务端 token session、.env 配置。
- 前端移除本机角色切换与 localStorage 主存储，登录后调用 API；加入账号删除、年龄自我声明、部署文档。
- MySQL 8.0.45 Windows 服务运行中；`npm run db:init` 已创建 `jianzhi` schema，真实多账号 API 集成测试已全部通过（注册/登录、身份隔离、故事/回应、邀请、双确认门禁、消息同步、排他冲突、单方退出）。
- 修复：排他约定校验改为“任一方已有其他 active 关系即拒绝”，符合“排他只能一对一”的规则；已结束关系的聊天接口返回 409。
- 修复前端：弹窗内 `data-action` 按钮（关闭、愿意继续认识、确认约定等）此前未绑定事件；登录/注册切换按钮此前未生效；`hidden` 属性被 `display:grid` 覆盖；静态资源增加 `Cache-Control: no-cache` 与版本号，避免手机/桌面端命中旧缓存。
- `npm run check` 通过；旧版 15 + 8 检查通过；`npm audit --omit=dev --audit-level=high` 无漏洞。
- 真实浏览器已走通：注册 → 发信 → 第二账号回应 → 邀请 → 接受并提交约定 → 第一账号确认；剩余另一方确认与聊天可在真机多账号继续验证。
- 当前是同一可信局域网内的 HTTP 功能验证方案，不可暴露公网或录入敏感个人信息。无人工举报审核。

## 2026-12-26 · 一键启动

- 新增 `scripts/launch.js`：检查 `.env` 与依赖 → 连接 MySQL（Windows 下必要时尝试启动 MySQL 服务）→ 数据表不存在时自动执行 `database/schema.sql` → 启动 Express（前端与 API 同源）→ 打印本机/局域网访问地址 → 自动打开浏览器。支持 `--no-open`、`--no-install`。
- `npm start` 改为调用一键启动；保留 `npm run start:plain` 原样启动。
- 根目录新增 `启动见字.bat`，`scripts/启动见字Demo.bat` 改为转发到同一脚本；README 与部署说明同步更新。
- 已实测冷启动与“服务已运行”两种情况；当前服务监听 `0.0.0.0:8765`，`/api/health` 返回 `{"ok":true}`。

## 2026-12-26 · 静态文件白名单

- 移除 `express.static(root)` 整目录托管，改为白名单：`/`、`/index.html`、`/styles.css`、`/app.js`、`/domain.js`；其余路径返回 404。
- 未登录访问 `/server.js`、`/db.js`、`/package.json`、`/docs/progress.md`、`/tests/api.test.mjs`、`/scripts/launch.js`、`/node_modules/...`、`/README.md`、`/database/schema.sql` 均已返回 404；前端资源与 API 正常。
- 响应头保留 `Cache-Control: no-cache`，增加 `X-Content-Type-Options: nosniff`。
- 全部测试通过。

## 2026-12-26 · 未登录提示与弹窗内反馈

- 未登录点击“写一封信”不再打开空表单，而是直接打开登录/注册弹窗，并提示“请先登录或注册，再写下你的来信。”。
- 弹窗打开时，`notify()` 除了顶部 toast 外，还会在 `.modal-card` 内追加一条底部吸底提示条 `.modal-notice`，避免提示被遮罩/弹窗遮挡看不到；3.2 秒后自动移除。
- `index.html` 静态资源版本号更新为 `v=0.2.2`。全部测试通过。

## 2026-12-26 · 选项单选样式修复

- 原因：`.field input{width:100%}` 让单选圆圈所在 input 被拉满整行，圆圈出现在行的水平中间。
- 修复：`.prompt-option input{width:auto;flex:0 0 auto;padding:0}`，`.prompt-option span{flex:1;text-align:left}`；单选圆圈固定在左侧，文案左对齐。
- 影响范围：写信选题、举报原因、分享对象选择等所有 `.prompt-option` 选项。静态资源版本号更新为 `v=0.2.3`。

## 2026-12-26 · 自己的信件隐藏无意义操作

- 自己写的信卡片只保留“收藏 / 查看回应 / 删除”，隐藏“我理解这份感受”和“举报”按钮。
- 服务端 `/api/stories/:id/reactions/:type` 原本就会对本人故事返回 404；前端不再展示这两个按钮，与后端规则一致。静态资源版本号更新为 `v=0.2.4`。

## 2026-12-26 · 架构收口：规则与文案全部由服务端提供

- 前端不再引用 `domain.js`：`app.js` 移除了 `PROMPTS`、`pairKey`、`currentAgreement`、`proposeTerms`、`canMessage`、`visibleProfile`、`makeNoteDraft` 的本地导入与本地计算。
- 话题问题文案改由 `GET /api/bootstrap` 返回 `prompts`（服务端与 `domain.js` 共用同一份 `PROMPTS`）。
- 相处说明草稿整理新增 `POST /api/notes/draft`，由服务端调用 `makeNoteDraft` 生成，前端只负责展示。
- 静态白名单移除 `/domain.js`，领域规则文件不再下发给浏览器；`/domain.js` 现返回 404。
- 修复「分享相处说明」按钮：原来把关系 UUID 当成用户 ID 去匹配 `members`，导致总是提示“找不到有效关系”；现在按关系 ID 找到活跃关系并弹出确认分享弹窗，提交时直接使用该关系 ID。
- 静态资源版本号更新为 `v=0.2.5`。`npm run check`、`tests/domain.test.mjs`、`tests/storage.test.mjs`、`tests/api.test.mjs` 全部通过。

## 2026-12-26 · 活跃关系期间禁止新邀请/接受邀请

- 问题：A 与 B 已是「正在认识」（`active`）时，A 仍可向 C 发出邀请，导致同时存在多段进行中关系。
- 规则（用户确认）：只要任一方已有一段 `active` 关系，就不能再发出新邀请，也不能接受新的邀请；排他冲突校验保持不变。
- 服务端：`POST /api/connections` 在事务内对双方用户加行锁并检查 `activeConnectionFor`，返回 409「你正在一段关系中，先结束现有关系再邀请他人。」或「对方正在一段关系中，暂时无法邀请。」；`POST /api/connections/:id/accept` 同样加锁检查，返回 409。
- 测试：`tests/api.test.mjs` 新增 active 状态下 C 邀请 B 被拒、B 邀请 C 被拒，以及旧邀请在对方进入 active 后无法完成排他约定的校验；全部通过。
- 已把现有测试库中遗留的一条 `testa ↔ testc` 待处理邀请标记为 `ended`。

## 2026-12-26 · 一键关闭脚本

- 新增 `scripts/stop.js`、`关闭见字.bat`，并在 `package.json` 增加 `npm run stop`。
- 读取 `.env` 的 `PORT`（默认 8765），通过 `netstat -ano`（Windows）/`lsof`（macOS/Linux）找到监听该端口的进程并结束；等待健康检查确认已停止。MySQL 服务不关闭，数据保留。
- 已实测：运行中关闭成功（PID 40572），再次运行提示“服务当前没有运行”。

## 2026-12-26 · 关系结束原因与自动关闭

- 问题：A 与 B 确认关系后，A 与 C 的未完成往来被自动置为 ended，但界面只显示“这段关系已结束”，没有说明原因。
- 数据库：`connections` 新增 `end_reason VARCHAR(40)`、`ended_by CHAR(36)`；`scripts/schema-upgrade.js` 在 `init-db` 和 `launch.js` 启动时自动补列，历史已结束记录回填为 `partner_active`。
- 服务端：所有结束路径写入原因——`declined`、`withdrawn`、`ended_by_user`、`blocked`、`story_deleted`、`account_deleted`、`partner_active`；`/api/bootstrap` 返回 `endedAt`、`endReason`、`endedBy`。
- 新行为：某一方双确认进入 active 时，该双方其他 `invited/negotiating` 往来自动关闭并记录 `partner_active`，对方刷新后在往来卡片看到原因与时间。
- 前端：结束卡片新增 `.end-reason` 提示，按原因与“是否我发起”显示不同文案（如“对方已开始一段新的关系，这段邀请已关闭。”）。
- 静态资源版本号更新为 `v=0.2.6`，API 测试补充结束原因断言并通过。
