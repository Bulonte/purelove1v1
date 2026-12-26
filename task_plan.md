# 多账号 MySQL 版本计划

## 目标
把单机 localStorage 原型升级为同源 Node.js API + MySQL 持久化应用，提供独立注册、登录和服务端身份校验，并迁移主要故事/回应/邀请/约定/消息工作流。

## 阶段
- [x] 检查项目结构、Node/MySQL 服务状态和 Context7 文档
- [x] 增加后端依赖、数据库 schema、环境配置与启动脚本
- [x] 实现密码注册登录、服务端会话及身份隔离 API
- [x] 迁移前端初始化、账号流程、资料/故事/连接/消息读写到 API
- [x] 更新 README 与内测部署文档
- [x] 运行静态检查、旧领域/存储测试、依赖审计
- [x] 本机 schema 初始化和真实 MySQL API 集成测试（已配置 .env 与专用数据库账号）

## 已发现约束
- MySQL 8.0.45 服务运行中；`.env` 已配置专用账号 `jianzhi_app`，`jianzhi` schema 已创建。
- 启动方式：双击 `启动见字.bat` 或 `npm start`；关闭：`关闭见字.bat` 或 `npm run stop`。

## 错误记录
| 错误 | 处理 |
|---|---|
| `mysqladmin -u root ping` 访问被拒 | 不猜密码；已按部署说明创建专用账号 `jianzhi_app` |
