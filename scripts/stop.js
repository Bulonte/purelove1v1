import { execFileSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const envPath = path.join(root, '.env');
const say = message => console.log(`[见字] ${message}`);

async function readPort() {
  if (process.env.PORT) return Number(process.env.PORT);
  if (!existsSync(envPath)) return 8765;
  try {
    const text = await readFile(envPath, 'utf8');
    const match = text.match(/^\s*PORT\s*=\s*(\d+)\s*$/m);
    if (match) return Number(match[1]);
  } catch {}
  return 8765;
}

async function isRunning(port) {
  try {
    const response = await fetch(`http://127.0.0.1:${port}/api/health`, { signal: AbortSignal.timeout(1500) });
    if (!response.ok) return false;
    return (await response.json())?.ok === true;
  } catch {
    return false;
  }
}

function listenerPids(port) {
  try {
    if (process.platform === 'win32') {
      const output = execFileSync('netstat', ['-ano', '-p', 'TCP'], { encoding: 'utf8' });
      const pids = new Set();
      for (const line of output.split(/\r?\n/)) {
        if (!/LISTENING/i.test(line)) continue;
        const match = line.trim().match(/^\S+\s+\S+:(\d+)\s+\S+\s+LISTENING\s+(\d+)\s*$/i);
        if (match && Number(match[1]) === port) pids.add(Number(match[2]));
      }
      return [...pids];
    }
    const output = execFileSync('lsof', ['-ti', `tcp:${port}`, '-sTCP:LISTEN'], { encoding: 'utf8' });
    return [...new Set(output.split(/\s+/).filter(Boolean).map(Number))];
  } catch {
    return [];
  }
}

function killProcess(pid) {
  if (process.platform === 'win32') execFileSync('taskkill', ['/PID', String(pid), '/T', '/F'], { stdio: 'ignore' });
  else process.kill(pid, 'SIGTERM');
}

async function waitStopped(port) {
  for (let attempt = 0; attempt < 20; attempt++) {
    if (!(await isRunning(port))) return true;
    await new Promise(resolve => setTimeout(resolve, 250));
  }
  return !(await isRunning(port));
}

async function main() {
  const port = await readPort();
  const running = await isRunning(port);
  const pids = listenerPids(port);
  if (!running && !pids.length) {
    say(`服务当前没有运行（端口 ${port}）。`);
    return;
  }
  if (!pids.length) {
    say(`端口 ${port} 有响应，但找不到对应的监听进程。请在启动服务的终端里按 Ctrl+C 关闭。`);
    process.exitCode = 1;
    return;
  }
  for (const pid of pids) {
    try {
      killProcess(pid);
      say(`已结束进程 PID ${pid}。`);
    } catch (error) {
      say(`结束进程 PID ${pid} 失败：${error.message}`);
      process.exitCode = 1;
    }
  }
  if (await waitStopped(port)) {
    say(`服务已关闭（端口 ${port}）。数据库 MySQL 服务保持运行，数据不会丢失。`);
  } else {
    say(`端口 ${port} 仍有响应，请手动关闭占用进程。`);
    process.exitCode = 1;
  }
}

main().catch(error => {
  console.error(`\n[见字] 关闭失败：${error.message}\n`);
  process.exit(1);
});
