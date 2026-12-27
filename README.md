# 见字

**在故事里，认真认识一个人。**

“见字”围绕真实经历、关系边界与双方选择设计。v0.2 将单机角色模拟升级为独立账号、MySQL 持久化和手机浏览器访问；规则与数据全部由服务端校验和保存，前端只负责展示与提交。

本仓库还包含独立互动作品[《带上我的眼睛》](borrow-my-eyes/README.md)：通过用户主动分享的画面与话语，让海底声学站值夜班的林遥认识陆地。它是同一队伍提交的第二个 Web Demo，代码、运行说明与数据目录独立，评委可按子项目 README 单独启动。原始仓库：[yeah14/borrow-my-eyes](https://github.com/yeah14/borrow-my-eyes)。

## 在线体验

- **见字**：[打开评委体验页](https://rewash-singular-powdery.ngrok-free.dev/#read)
- **带上我的眼睛**：[打开互动体验](https://majorette-defensive-lend.ngrok-free.dev/)

两个链接均为当前运行中的公网演示入口，ngrok 免费版首次访问可能先出现一次继续访问提示。网址只有在主机、应用和隧道持续运行时有效，服务关闭或重启后链接可能失效或变化。见字目前是未经人工审核的内测 Demo，请勿输入真实敏感信息；相机和 AI 对话功能需按页面提示授权。

> 当前提供临时公网评委体验，仍是小范围功能验证版本，没有人工内容审核、邮箱验证、密码找回或生产级安全运营。请只使用虚构/非敏感内容，不要提交真实个人、亲密或敏感信息；在线演示链接不代表可用于生产运营。

## 当前版本

- 独立用户名和密码注册、登录、退出；服务端随机会话与 HttpOnly Cookie
- bcrypt 密码哈希；用户和资料保存在 MySQL 8
- 故事发布、匿名/昵称、回应、收藏和表达理解
- 故事回应 → 邀请 → 对方互选 → 同版约定分别确认 → 私聊
- 关系提议版本、排他冲突服务端检查、单方结束及消息清理
- 按用户/关系授权的资料字段、相处说明私稿与分享撤回
- 举报记录、屏蔽和账号删除入口
- 同源静态前端与 API，无跨域配置

平台内排他不是现实关系核验；年龄只有用户自我声明。举报写入数据库但当前没有审核人员。请不要把本版本用于真实个人、亲密或敏感信息。

## 环境要求

- Node.js 22+
- MySQL Server 8.0+
- Windows PowerShell（启动脚本及下方例子）

## 首次配置

1. 在 MySQL 管理员环境为应用建立独立数据库账号，并给它 `jianzhi.*` 权限。请不要用 `root` 运行应用，也不要把密码放进仓库。
2. 复制环境样例并填写本机数据库地址、账号、密码和随机会话密钥：

   ```powershell
   Copy-Item .env.example .env
   ```

3. 安装 Node 依赖：

   ```powershell
   npm install
   ```

4. 首次 schema 初始化需要有 CREATE DATABASE 权限的管理员 MySQL 账号。按 [多账号内测部署说明](docs/多账号内测部署说明.md) 临时配置管理员凭据并运行：

   ```powershell
   npm run db:init
   ```

5. 把 `.env` 中数据库凭据改回应用专用账号，一键启动（检查依赖、MySQL、数据库 schema，启动前后端并自动打开浏览器）：

   - 双击项目根目录的 `启动见字.bat`（或 `scripts/启动见字Demo.bat`）
   - 或在终端运行：

   ```powershell
   npm start
   ```

   `npm start` 会依次：确认 `.env` 与依赖 → 连接 MySQL（Windows 下会尝试启动 `MySQL80` 服务）→ 数据表不存在时自动执行 `database/schema.sql` → 启动 Express（同时提供前端静态页面和 API）→ 打印本机与局域网地址 → 打开浏览器。脚本参数：`--no-open` 不自动打开浏览器，`--no-install` 不自动安装依赖。只想原样启动服务可用 `npm run start:plain`。

   关闭服务：双击 `关闭见字.bat`，或在终端运行 `npm run stop`。脚本会找到监听 8765 端口的进程并结束它；MySQL 服务保持运行，数据不会丢失。

6. 电脑打开 `http://127.0.0.1:8765/`。需要手机连接同一 Wi-Fi 时，启动脚本会列出各网卡的局域网地址（选 WLAN/Wi-Fi 那一个，忽略 VMware、VPN 等虚拟网卡），手机访问 `http://电脑IP:8765/`；防火墙只对可信局域网开放此端口。不要配置公网端口转发。

配置项参考 `.env.example`。真实 `.env` 已加入忽略规则，不应提交。

## 多账号验证路径

1. 在设备 A 注册账号 A，在设备 B 注册账号 B。
2. A 发布一封来信；B 刷新后浏览并回应。
3. A 查看回应并发出邀请；B 独立接受。
4. 双方分别提交/确认约定。第一人确认后，第二人确认前仍不能聊天；提议修改会创建新版本。
5. 双方确认同一版本后可以发消息、刷新后同步。
6. 用第三个账号尝试建立排他约定，验证服务端冲突检查；任一方退出或屏蔽后，对话关闭。
7. 任一方处于「正在认识」时，再向第三人发邀请或接受旧邀请都会被服务端拒绝（409）；此前未完成的往来会自动关闭，并在往来卡片显示结束原因与时间。

## 项目结构

| 文件或目录 | 用途 |
|---|---|
| `index.html`、`styles.css`、`app.js` | 浏览器界面与 API 交互 |
| `server.js` | Express API、认证、权限、关系状态与同源静态服务 |
| `db.js` | MySQL 连接池和事务 |
| `database/schema.sql` | 用户、会话、资料、故事、关系和安全记录表 |
| `scripts/init-db.js` | 建立/确认 MySQL schema |
| `scripts/launch.js` | 一键启动：环境检查、MySQL 检测/建表、启动服务、打印地址 |
| `scripts/schema-upgrade.js` | 启动时自动补齐新增数据库字段（如关系结束原因） |
| `启动见字.bat` | Windows 双击一键启动入口 |
| `scripts/stop.js`、`关闭见字.bat` | 一键关闭：结束占用端口的服务进程，MySQL 保持运行 |
| `domain.js` | 可复用领域规则与草稿整理（仅服务端与测试引用，不再下发给浏览器） |
| `seed.js`、`storage.js` | 旧版单机演示模块，仅供原有测试/逻辑参考，不再作为线上数据源 |
| `tests/` | `domain.test.mjs`、`storage.test.mjs`（旧版）与 `api.test.mjs`（真实 MySQL API 集成测试） |
| `docs/` | 产品、技术与部署文档 |

## 检查

```powershell
npm run check
node --experimental-default-type=module tests/domain.test.mjs
node --experimental-default-type=module tests/storage.test.mjs
node --env-file-if-exists=.env tests/api.test.mjs
npm audit --omit=dev --audit-level=high
```

## 数据与限制

MySQL 中的故事、私聊、关系和举报记录会持续保存。当前没有后台审核、举报响应、邮箱验证、密码重置、限流、审计后台或自动数据清理。使用 HTTP Cookie 的局域网模式仅适合可信网络，不提供传输加密。不要将 8765 端口暴露到互联网。

正式开放前必须增加 HTTPS、限流及滥用防护、备份和删除策略、实际年龄与账号安全方案、审核团队流程、隐私条款以及部署安全检查。此前不要收集真人敏感资料。

## 文档

- [产品概念初稿](docs/产品概念初稿_认真关系交友.md)
- [单机版技术方案](docs/认真关系交友_最小Demo项目计划与技术方案.md)
- [多账号内测部署说明](docs/多账号内测部署说明.md)
- [开发推进计划](docs/开发推进计划.md)
- [进度记录](docs/progress.md)

## License

尚未指定。公开仓库前请确定许可证并添加 `LICENSE` 文件。
