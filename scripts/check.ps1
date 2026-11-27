# 提交前检查：跑不绿就不许提交。
#
# 【为什么要有这个脚本】这一轮我**带着红的测试提交了一次**。两个原因：
#   1. 改了函数签名后只跑了 go build —— 而 go build **不编译测试文件**；
#   2. 提交那步把 `go test` 的输出管道给了 Select-String，
#      而 PowerShell 里管道的退出码取的是**最后一个命令**的 —— 失败被吞掉了。
# 所以这里：先跑测试、**先取退出码**、再打印，任一环节失败就退出非 0。
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\env.ps1" | Out-Null
Set-Location (Split-Path $PSScriptRoot -Parent)

$failed = @()

Write-Host '[check] gofmt …'
$fmt = & gofmt -l cmd internal desktop
if ($LASTEXITCODE -ne 0) { $failed += 'gofmt 执行失败' }
if ($fmt) { $failed += "gofmt 未格式化: $($fmt -join ', ')" }

Write-Host '[check] go vet …'
& go vet -unsafeptr=false ./... 2>&1 | Out-Host
if ($LASTEXITCODE -ne 0) { $failed += 'go vet 失败' }

Write-Host '[check] 前端构建（vite）…'
Push-Location 'desktop/frontend'
& npm run build 2>&1 | Select-Object -Last 3 | Out-Host
$feCode = $LASTEXITCODE
# ---------------------------------------------------------------------------
# 兜底补回 embed 占位文件（dist/.keep）。
#
# 【为什么这层兜底要保留】主力机制已经是 vite.config.js 里的 keepDistPlaceholder
# 插件（构建收尾自己写回 .keep，见 desktop/frontend/tests/keepdist.test.mjs）。
# 但 //go:embed all:frontend/dist 要求"至少一个文件"是**硬约束**：
# 万一插件哪天被改坏/删掉（或将来别的构建工具接手前端），这里少补一次，
# 代价就是接下来 go vet / go test 整片编译不过 —— 而补一次的成本是零。
# 相反方向的误伤也没有：dist 在构建前刚被清空过，不存在"删掉真产物"的风险。
# 所以这里保留了"插件负责正常路径、脚本负责兜住最坏情况"的双保险。
#
# 【不让兜底掩盖插件失效】下面这条检查在插件没写出 .keep 时**会显式警告**：
# 兜底照旧补上（本次检查不会因此变红），但"插件坏了"这件事在输出里可见，
# 不会被静默吞掉。真正的回归拦截交给 tests/keepdist.test.mjs。
# ---------------------------------------------------------------------------
# 【正确的路径是 dist/.keep，不是 .keep】这段代码此刻的工作目录是 desktop/frontend
# （上面 Push-Location 过），占位文件在 dist\ 里。写成 '.keep' 会永远判为"不存在"——
# 于是这条检查天天误报插件失效，反而把插件真正的健康状态掩盖掉（本文件曾一度这么写）。
if (-not (Test-Path 'dist/.keep' -PathType Leaf)) {
    Write-Warning 'vite 构建收尾没有留下 dist/.keep（keepDistPlaceholder 插件没生效？）；本次由 check.ps1 兜底补回，插件应当自己完成这件事'
}
New-Item -ItemType File -Force (Join-Path $PSScriptRoot '..\desktop\frontend\dist\.keep') | Out-Null
Write-Host '[check] 前端单测（vitest，npm test）…'
# 【为什么必须并入这道门禁】`npm test` 一直是"手动跑"的既有缺口：314 条前端单测
# （覆盖菜单定位纯函数、底栏状态机、夹具契约等）不在 check.ps1 里，谁忘了跑谁就可能
# 带着红提交。与 go test 同一条纪律：**先取退出码，再看输出**（管道会吞掉退出码）。
#
# 顺序放在 vite build 之后：单测里有夹具契约（tests/fixtures/*.mjs）与构建产物断言，
# 构建先过能让失败原因更干净（"构建就坏了"与"单测逻辑坏了"不会混在一起）。
#
# 【为什么用 & 调 npm 而不是 npm.cmd】pwsh 下 npm 是 npm.cmd 的 shim，`& npm test`
# 走 PATHEXT 解析，和终端里手敲完全一致；写死 npm.cmd 会让"终端能跑、脚本跑不了"
# 这类环境差异重新出现。
& npm test 2>&1 | Select-Object -Last 8 | Out-Host
$feTestCode = $LASTEXITCODE
Pop-Location
if ($feCode -ne 0) { $failed += '前端构建失败' }
if ($feTestCode -ne 0) { $failed += '前端单测未全绿（npm test，见上方 vitest 输出）' }

Write-Host '[check] go test（全部包）…'
# 不再带 with_utls / with_quic：那是内嵌 sing-box 的标签，已随 sing-box 摘除
# （唯一的内核 mihomo 不需要构建标签）。
& go test -count=1 ./... 2>&1 | Out-Host
if ($LASTEXITCODE -ne 0) { $failed += 'go test 未全绿' }

if ($failed.Count) {
  Write-Host ''
  Write-Host '[check] ❌ 未通过：' -ForegroundColor Red
  $failed | ForEach-Object { Write-Host "  - $_" -ForegroundColor Red }
  exit 1
}
Write-Host ''
Write-Host '[check] ✅ 全部通过（gofmt / 前端构建 / 前端单测 / go vet / go test）' -ForegroundColor Green