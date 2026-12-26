# 多账号版本发现

- Node.js v22.14.0、npm 10.9.2；MySQL Server 8.0.45 的 Windows 服务 `MySQL80` 正在运行。
- MySQL CLI 可执行，但 `mysqladmin -u root ping` 返回 `Access denied for user 'root'@'localhost' (using password: NO)`。未发现 `MYSQL*` 环境变量。
- 计划采用 Express 同源静态服务与 REST API、mysql2/promise 连接池、bcryptjs 密码哈希、随机 opaque session token（数据库只存 token hash）及 HttpOnly cookie。
- Schema 不自动导入角色样例到真人库；注册用户独立。旧 localStorage 数据不直接上传，防止误把演示身份混入真实账号。
- Context7 已查询 Express、mysql2/promise、bcryptjs 当前用法。
