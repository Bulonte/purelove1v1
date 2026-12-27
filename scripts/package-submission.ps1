param(
  [Parameter(Mandatory = $true)]
  [string]$TeamName,
  [string]$VideoPath = "submission/演示视频.mp4"
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$video = Join-Path $root $VideoPath
if (-not (Test-Path $video -PathType Leaf)) {
  throw "缺少真实实机演示视频：$video。请先录制 1–3 分钟视频并放入 submission/演示视频.mp4。"
}
if ($TeamName -match '[\\/:*?"<>|]' -or [string]::IsNullOrWhiteSpace($TeamName)) {
  throw "队伍名称不能为空，且不能包含文件名非法字符。"
}

$stage = Join-Path ([IO.Path]::GetTempPath()) ("jianzhi-submission-" + [guid]::NewGuid().ToString("N"))
$zip = Join-Path $root ("见字-{0}.zip" -f $TeamName.Trim())
New-Item -ItemType Directory -Path $stage | Out-Null
try {
  $files = @(
    "README.md", "index.html", "styles.css", "app.js", "server.js", "db.js",
    "domain.js", "storage.js", "seed.js", "package.json", "package-lock.json",
    ".env.example", "启动见字.bat", "关闭见字.bat"
  )
  foreach ($file in $files) { Copy-Item (Join-Path $root $file) $stage }
  foreach ($dir in @("database", "scripts", "tests", "docs", "borrow-my-eyes")) {
    Copy-Item (Join-Path $root $dir) $stage -Recurse
  }
  foreach ($relative in @(
    "borrow-my-eyes/.git", "borrow-my-eyes/node_modules", "borrow-my-eyes/web/node_modules",
    "borrow-my-eyes/web/dist", "borrow-my-eyes/data", "borrow-my-eyes/.env.local"
  )) {
    Remove-Item (Join-Path $stage $relative) -Recurse -Force -ErrorAction SilentlyContinue
  }
  $videoDir = Join-Path $stage "submission"
  New-Item -ItemType Directory -Path $videoDir | Out-Null
  Copy-Item $video (Join-Path $videoDir "演示视频.mp4")

  $forbidden = Get-ChildItem $stage -Recurse -Force | Where-Object {
    $_.Name -in @(".env", ".env.local", "node_modules", ".git") -or
    $_.Name -match '\.(sqlite|sqlite3|db)$' -or
    $_.FullName -match '[\\/]data[\\/]'
  }
  if ($forbidden) { throw "打包目录发现本地密钥、数据库或依赖：$($forbidden.FullName -join ', ')" }
  Compress-Archive -Path (Join-Path $stage "*") -DestinationPath $zip -Force
  Write-Output "提交包已生成：$zip"
} finally {
  Remove-Item $stage -Recurse -Force -ErrorAction SilentlyContinue
}
