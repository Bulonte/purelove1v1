import { spawn, spawnSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import { copyFile, readFile } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import mysql from 'mysql2/promise';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const envPath = path.join(root, '.env');
const examplePath = path.join(root, '.env.example');
const serverPath = path.join(root, 'server.js');
const initPath = path.join(root, 'scripts', 'init-db.js');
const noOpen = process.argv.includes('--no-open');
const noInstall = process.argv.includes('--no-install');

const say = message => console.log(`[见字] ${message}`);

function fail(message) {
  console.error(`\n[见字] 启动失败：${message}\n`);
  process.exit(1);
}

async function loadEnv() {
  if (!existsSync(envPath)) {
    if (existsSync(examplePath)) await copyFile(examplePath, envPath);
    fail('还没有 .env。已从 .env.example 复制一份，请先填写 DB_USER、DB_PASSWORD、DB_NAME 和 SESSION_SECRET，再重新运行。');
  }
  const text = await readFile(envPath, 'utf8');
  const parsed = {};
  for (const line of text.split(/\r?\n/)) {
    const match = line.match(/^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)\s*$/);
    if (!match) continue;
    let value = match[2].trim();
    if ((value.startsWith('"') && value.endsWith('"')) || (value.startsWith("'") && value.endsWith("'"))) value = value.slice(1, -1);
    parsed[match[1]] = value;
  }
  for (const key of ['DB_HOST', 'DB_USER', 'DB_PASSWORD', 'DB_NAME', 'SESSION_SECRET']) {
    if (!process.env[key] && !parsed[key]) fail(`.env 缺少配置项 ${key}。`);
  }
  const merged = { ...parsed, ...process.env };
  for (const [key, value] of Object.entries(merged)) if (process.env[key] === undefined) process.env[key] = value;
  if ((process.env.SESSION_SECRET || '').length < 32) fail('SESSION_SECRET 至少需要 32 个字符。');
}

function ensureDependencies() {
  if (existsSync(path.join(root, 'node_modules', 'express'))) return;
  if (noInstall) fail('缺少 node_modules，请先运行 npm install。');
  say('尚未安装依赖，正在运行 npm install …');
  const result = spawnSync('npm', ['install'], { cwd: root, stdio: 'inherit', shell: process.platform === 'win32' });
  if (result.status !== 0) fail('npm install 失败，请检查网络或 Node.js 安装。');
}

async function connectDatabase({ startService = false } = {}) {
  const options = {
    host: process.env.DB_HOST || '127.0.0.1',
    port: Number(process.env.DB_PORT || 3306),
    user: process.env.DB_USER,
    password: process.env.DB_PASSWORD,
    connectTimeout: 5000
  };
  try {
    const connection = await mysql.createConnection(options);
    return connection;
  } catch (error) {
    if (!startService || process.platform !== 'win32') throw error;
    const serviceNames = ['MySQL80', 'MySQL', 'MySQL84', 'MySQL57'];
    let started = false;
    for (const name of serviceNames) {
      const result = spawnSync('net', ['start', name], { encoding: 'utf8' });
      if (result.status === 0) { started = true; say(`已尝试启动 Windows 服务 ${name}。`); break; }
    }
    if (!started) throw error;
    for (let attempt = 0; attempt < 10; attempt++) {
      await new Promise(resolve => setTimeout(resolve, 1000));
      try { return await mysql.createConnection(options); } catch {}
    }
    throw error;
  }
}

async function ensureSchema() {
  let connection;
  try {
    connection = await connectDatabase({ startService: true });
  } catch (error) {
    fail(`无法连接 MySQL（${process.env.DB_USER}@${process.env.DB_HOST}:${process.env.DB_PORT || 3306}）：${error.message}。请确认 MySQL 服务已启动，且 .env 中的数据库账号密码正确。`);
  }
  try {
    await connection.query(`USE \`${process.env.DB_NAME}\``);
    const [tables] = await connection.query("SHOW TABLES LIKE 'users'");
    if (tables.length) {
      const { upgradeSchema } = await import('./schema-upgrade.js');
      await upgradeSchema(connection, process.env.DB_NAME);
      say('数据库 schema 已就绪。');
      return;
    }
  } catch (error) {
    if (error.code !== 'ER_BAD_DB_ERROR') {
      if (error.code === 'ER_DBACCESS_DENIED_ERROR' || error.code === 'ER_ACCESS_DENIED_ERROR') {
        fail(`数据库账号 ${process.env.DB_USER} 没有访问数据库 ${process.env.DB_NAME} 的权限：${error.message}`);
      }
      fail(`检查数据库失败：${error.message}`);
    }
  } finally {
    await connection.end();
  }
  say('检测到数据库或数据表尚未创建，正在初始化 schema …');
  const result = spawnSync(process.execPath, ['--env-file-if-exists=.env', initPath], { cwd: root, stdio: 'inherit' });
  if (result.status !== 0) {
    fail('自动初始化 schema 失败。请按 docs/多账号内测部署说明.md 用有建库权限的 MySQL 管理员账号运行一次 npm run db:init。');
  }
}

async function checkRunning(port) {
  try {
    const response = await fetch(`http://127.0.0.1:${port}/api/health`, { signal: AbortSignal.timeout(2000) });
    if (!response.ok) return false;
    const body = await response.json();
    return body?.ok === true;
  } catch {
    return false;
  }
}

function lanAddresses() {
  const list = [];
  for (const [name, entries] of Object.entries(os.networkInterfaces())) {
    for (const entry of entries || []) {
      if (entry.family !== 'IPv4' || entry.internal) continue;
      if (entry.address.startsWith('169.254.')) continue;
      list.push({ name, address: entry.address });
    }
  }
  return list;
}

function openBrowser(url) {
  if (noOpen) return;
  try {
    if (process.platform === 'win32') spawn('cmd', ['/c', 'start', '', url], { stdio: 'ignore', detached: true }).unref();
    else if (process.platform === 'darwin') spawn('open', [url], { stdio: 'ignore', detached: true }).unref();
    else spawn('xdg-open', [url], { stdio: 'ignore', detached: true }).unref();
  } catch {}
}

function printAddresses(port) {
  const local = `http://127.0.0.1:${port}/`;
  const host = process.env.HOST || '0.0.0.0';
  say(`本机访问：${local}`);
  if (host === '0.0.0.0' || host === '::') {
    const addresses = lanAddresses();
    if (!addresses.length) say('未检测到局域网 IPv4 地址；手机访问前请确认电脑已连接 Wi-Fi。');
    for (const { name, address } of addresses) say(`局域网（${name}）：http://${address}:${port}/`);
    say('手机与电脑需在同一 Wi-Fi，且防火墙允许 8765 端口。');
  }
}

async function main() {
  say('正在检查启动环境 …');
  await loadEnv();
  ensureDependencies();
  await ensureSchema();

  const port = Number(process.env.PORT || 8765);
  if (await checkRunning(port)) {
    say(`服务已经在运行（端口 ${port}），无需重复启动。`);
    printAddresses(port);
    openBrowser(`http://127.0.0.1:${port}/`);
    return;
  }

  const child = spawn(process.execPath, ['--env-file-if-exists=.env', serverPath], { cwd: root, stdio: 'inherit' });
  let exited = false;
  child.on('exit', code => { exited = true; process.exitCode = code ?? 0; });
  process.on('SIGINT', () => { if (!exited) child.kill('SIGINT'); });
  process.on('SIGTERM', () => { if (!exited) child.kill('SIGTERM'); });

  for (let attempt = 0; attempt < 40; attempt++) {
    if (exited) return;
    if (await checkRunning(port)) {
      say(`服务已启动：端口 ${port}`);
      printAddresses(port);
      openBrowser(`http://127.0.0.1:${port}/`);
      return;
    }
    await new Promise(resolve => setTimeout(resolve, 250));
  }
  if (!exited) say('服务启动较慢，请稍候查看终端输出；如端口被占用请关闭占用进程后重试。');
}

main().catch(error => fail(error.message));
