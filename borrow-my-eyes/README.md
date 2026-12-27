# 见字 · 带上我的眼睛

**见字的视觉互动体验** · [返回见字项目主页](../README.md) · [原始独立仓库](https://github.com/yeah14/borrow-my-eyes)

> 如果你无法见到我的文字，那么我会带上你的眼睛。

本目录保存这一体验的独立运行实现；它与见字的故事互动共同表达“从分享开始认识彼此”。

林遥在深海声学站值夜班。她看不到陆地上的日落，只能从你分享的画面和话语里认识你的世界。她会留意一些细节，有时追问，有时安静地陪你。下一次举起相机时，你会不会因为她刚才说的话，换一个角度？

![带上我的眼睛 · 深海声学站](web/public/entry-card.svg)

## 在线体验

这是见字主页中的视觉互动体验，也可以[直接打开体验页面](https://majorette-defensive-lend.ngrok-free.dev/)。链接使用临时 ngrok 公网入口；首次访问可能出现继续访问提示，网址依赖演示主机、服务和隧道持续运行，关闭或重启后可能失效或变化。当前使用 Live 模型，主动分享的文字和图像会发送给配置的模型供应商；请勿输入或拍摄敏感信息。相机需要 HTTPS 与浏览器授权。

## 本地运行

默认 `demo` 模式使用本地样例和规则，**无需模型密钥、测试账号或摄像头**。首次安装依赖需要联网。准备 Go 1.25+、Node.js 22.12+（或 20.19+）、npm，在终端执行：

```sh
git clone https://github.com/yeah14/borrow-my-eyes.git
cd borrow-my-eyes
npm --prefix web ci
npm --prefix web run build
go run ./cmd/launcher
```

打开 [本机体验页](http://127.0.0.1:8787)，保持终端运行，按 `Ctrl+C` 停止。修改前端后需重新构建。

1. 输入一个新的普通昵称，阅读并勾选归档授权。长期记忆可单独选择。
2. 选择「杯影」，预览后确认发送。读完林遥的回应，再选「转个角度」或输入一句话。
3. 点击「今天先到这儿」查看回顾。重新使用相同昵称，可以在「用户归档 / 林遥记忆」查看记录。

## 用手机分享真实画面

复制 `.env.example` 为仓库根目录的 `.env.local`，将 `EYES_MODE` 改为 `live`，填写 `EYES_CHAT_URL`（完整 HTTPS Chat Completions 地址）、`EYES_MODEL`（支持图片输入的模型）和 `EYES_API_KEY`。重启服务。进程环境变量优先于文件。模型请求由 Go 服务发出，失败不会自动切回样例。

手机相机需要可信 HTTPS 和浏览器授权。可以手动拍照、从相册选择，或主动开启「前台同行」，由浏览器筛选稳定、有变化的画面再分享。页面转入后台时停止同行。

Windows 完成上述依赖安装后，可任选一个脚本启动，**不需要先运行本地服务**：

- `start-public.cmd`：需安装 [cloudflared](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/)。使用终端输出的完整临时邀请链接或二维码，重启后会变化。
- `start-ngrok.cmd`：需安装 [ngrok](https://ngrok.com/download) 并在本机完成账号授权。使用账号的开发域名，根网址公开，访问者无需邀请码。免费版可能显示访问提示页。

公网链接仅在电脑联网、隧道及服务运行期间可用。Live 模式会产生模型费用，请设置供应商预算并在演示后关闭隧道。队友网站可将 `web/public/entry-card.svg` 作为跳转图片。

## 归档、记忆和权限

- 普通昵称不验证身份。同名访问者可查看归档、管理记忆，请使用非敏感的测试素材，避开人脸、证件、地址和私人屏幕。Live 模式下分享的图文还会交由模型供应商处理。
- 本机模式默认在 `data/users/` 保存 SQLite 归档和图片，可通过 `EYES_USER_DATA_DIR` 修改目录。隧道模式的聊天和图片保存在临时目录，正常退出时清理；已授权的长期记忆跨启动保留。
- 普通用户最多保留 32 条长期记忆，每条自最后更新起保留 180 天，读取时清理过期项。超级用户不设条数和过期限制。用户及管理员可单独清除长期记忆。
- 管理页位于 `/admin`。管理员需自行配置 `EYES_ADMIN_PASSWORD`，未配置时受保护账号不可登录。管理页可查看用户、会话与长期记忆，清除记忆或删除普通用户记录。请勿提交本地配置、凭证、数据库或个人图片。

## 开发与检查

`web/` 是 TypeScript + Vite 前端；`cmd/launcher/` 启动服务和隧道；`server/` 负责同源 API、模型调用、会话与 SQLite 存储。早期设计思路见[技术方案](docs/技术方案.md)。

```sh
npm --prefix web run lint
npm --prefix web test
npm --prefix web run build
go vet ./...
go test ./...
go build ./...
```
