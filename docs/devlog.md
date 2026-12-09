# PicoHop 开发日志（devlog）

> 本文件由接手开发者持续维护。结构与写法固定如下，不随轮次变化：
>
> - **一级标题 = 大阶段**（`# 阶段N：…`）
> - **二级标题 = 小阶段**（`## N.M …`）
> - **三级标题 = 具体任务**（`### 任务 T…`），每条任务必须含六项：
>   `执行人` / `时间（北京时间）` / `任务需求` / `执行过程` / `踩过的坑` / `备注`
>
> 时间一律写北京时间为准（UTC+8），精确到分钟。
> `踩过的坑` 只写真实踩到的，不写推测；`备注` 可以是对坑的进一步解释，
> 也可以写"任务做完之后才发现的问题、返工原因与处理结果"。
>
> 与既有文档的分工：
> `docs/PROJECT_PROGRESS.md` 记功能与设计演进，`docs/COMMIT_HISTORY.md` 记提交级细节，
> `docs/ARCHITECTURE.md` 只在结构性改动后更新，本文件记"每一轮谁做了什么、怎么做的、哪里翻车"。
>
> **提交约定（2026-11-28 起，接手开发者补充）**：
> 1. **每个任务必须有独立 git 提交**，不许"攒一堆再一起提交"。提交只在本地，不推送。
> 2. 提交信息用 `类型(范围): 一句话` 格式，与既有仓库风格一致（`fix:` / `feat:` / `docs:` / `test:`）。
> 3. **提交与文档必须互相登记**：每次提交要同时做三件事 ——
>    ① 在 `docs/COMMIT_HISTORY.md` 的「提交索引」加一行（编号顺延，列填**与 git 提交完全一致的 subject**）；
>    ② 在同文件末尾新增 `## <编号>` 详细章节（改了什么文件、为什么、验证方式、已知遗留）；
>    ③ 在本文件对应任务里补上"关联提交"（写 subject，可附短 hash）。
> 4. 提交前跑 `.\scripts\check_history.ps1`，它拿最近 5 个提交与本文件比对，缺登记直接红。

---

# 阶段一：接手与基线建立

## 1.1 代码库收口与基线确认

### 任务 T1.1.1 接手仓库现状分析

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28 01:18（北京时间）
- **任务需求**：接手 `F:\chain_proxy`（PicoHop），在不改动任何用户状态的前提下完成静态分析，
  产出可交付给协作方（网页端 Gemini）的共同基线报告；查清当前代码是否可构建、测试是否全绿、
  工作区有没有遗留脏改动。
- **执行过程**：
  1. 读 `README.md`（功能面与构建方式）、`docs/ARCHITECTURE.md`（362 行，模块划分与关键取舍）、
     `docs/VERIFY_DISCIPLINE.md`（只读验证纪律）、`docs/PROJECT_PROGRESS.md` 尾部（最近轮次）。
  2. 统计规模：Go 源码 79 文件 / 25,084 行；Go 测试 95 文件 / 23,621 行；
     前端 40 文件 / 14,752 行（`refs/`、`.cache/`、`dist/` 已排除）。
  3. 查仓库状态：分支 `main`，HEAD `467d4dd`，`git status` 显示 4 个前端测试夹具
     （`desktop/frontend/tests/fixtures/{api,element-plus,wails-recorder,wails-stub}.mjs`）
     处于"已删除、未暂存"。
  4. 跑 `go build ./...` → 退出码 0（首次运行触发依赖下载，网络可达）。
  5. 跑 `cd desktop/frontend; npm test` → 290 条：286 通过 / 4 失败，
     4 条失败全部指向缺失的 `tests/fixtures/*`。
  6. 核对工具链：go1.25.5 ✅、node v22.23.2 ✅、npm 10.9.8 ✅、`node_modules` 与 `dist` 均已存在。
  7. 产出 `PicoHop_代码库分析报告.md`（架构/基线/风险点/协作纪律/待确认事项/推进顺序）。
- **踩过的坑**：
  1. **PowerShell 不支持 heredoc**。直接写 `python - <<'PY'` 会被 pwsh 解析器拒绝
     （报 `The '<' operator is reserved for future use`）。改用"先 `Write` 落一个 `.py` 脚本、
     再 `python <脚本路径>`"的方式，才拿到 PDF/xlsx 的解析结果。
  2. **`Measure-Object -Line` 的行数与编辑器行号不是一回事**。统计时它报
     `PROJECT_PROGRESS.md` 1026 行，而 `Grep -n` 报的行号到 1379 —— 前者统计的是"非空行/换行符"口径，
     后者是真实行号。批量统计只能用前者的相对量级，定位必须用后者。
  3. **`git status` 的 ` D` 不能只看一眼就当"用户有意删除"**。这 4 个夹具被 21 处引用，
     且位于 `tests/fixtures/`（测试基础设施）而非产品代码，结合 `npm test` 的 4 条失败，
     才能判定是误删而不是重构。先跑测试再下结论，比猜快得多。
  4. **首次 `go build` 会联网下载依赖**（mihomo、wails、wireguard 等）。把它当成"编译失败"
     会误判；退出码 0 才是判据。
- **备注**：
  - **关联提交**：`docs(devlog): 建立开发日志规范并补记 T1.1.1 接手基线分析`（COMMIT_HISTORY 第 094 条）。
  - 本次分析**全程只读**：没有写 `data\config.json`，没有改注册表/系统代理，没有删除任何文件。
    本任务的提交只包含文档（`docs/devlog.md`、`docs/COMMIT_HISTORY.md`），不含产品代码。
  - 遗留待主人确认的三件事（已写入分析报告第 9 节）：
    ① 是否允许 `git checkout -- desktop/frontend/tests/fixtures/*.mjs` 恢复夹具；
    ② 本轮开发是"只留工作区改动"还是"允许本地 commit（不推送）"；
    ③ 是否允许跑会打真实节点的 `test_e2e.ps1` / `test_wg.ps1`。
  - 已发现的工程缺口（非本次引入）：`scripts/check.ps1` 的门禁只跑 `npm run build`，
    **不跑前端单测**（`npm test`，290 条）。前端测试长期处于无门禁保护状态，
    这也是 4 条红能一直躺在工作区里的原因。建议把 `npm test` 并入 `check.ps1`（待批准后做）。
  - `go test ./...` 本次未跑（文档记录全量约 49s 全绿），开工第一步应自行跑一遍建立可信基线，
    不要引用历史结论当现状。

## 1.2 开发分支与协作方式

### 任务 T1.2.1 建立开发分支 `feat/ux-refine`

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28 01:35（北京时间）
- **任务需求**：主人要求"两位开发者不许在 `main` 上直接开发，先复制一个分支，
  等全部做完、停桥之后由主人验收，再合并回 `main`"。本轮只做"建分支"这一件事。
- **执行过程**：
  1. 确认 `main` 当前 HEAD 为 `ec1c8de`（37 个提交领先 `origin/main`，仓库一直只本地提交、不推送）。
  2. `git checkout -b feat/ux-refine`，从 `ec1c8de` 切出，工作区改动（4 个被误删的测试夹具）随之带到新分支。
  3. 校验：`git branch -vv` 显示 `feat/ux-refine` 与 `main` 同指向 `ec1c8de`。
- **踩过的坑**：
  1. **`docs/` 被 `.gitignore` 排除**（只放行 `docs/USER_GUIDE.md`），第一次 `git add docs/devlog.md`
     直接被拒（`The following paths are ignored`）。按"回滚需要文档可追溯"的要求，改用
     `git add -f` 强制纳入跟踪，且**不改 `.gitignore` 规则本身**；如需撤销用
     `git rm --cached docs/devlog.md docs/COMMIT_HISTORY.md`。
  2. **分支不是"复制一份代码"**：git 的分支只是指针，切分支后工作区的未提交改动会跟过去。
     因此必须确认"这条未提交的误删"跟到新分支后不会被顺手提交。
- **备注**：
  - **关联提交**：`chore(branch): 建立开发分支 feat/ux-refine，主分支只读待验收`（COMMIT_HISTORY 第 095 条）。
  - 约定：全部任务完成后停在 `feat/ux-refine`，由主人验收再合并；期间 `main` 不再有任何新提交。
  - 主人授权：除已列出的 5 项完善 + 1 项 bug 外，两位开发者可自行决策更优方案（只对结果与体验负责）。

## 1.3 基线恢复与源码摸底

### 任务 T1.3.1 恢复全绿基线并完成只读源码摸底

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28 03:10（北京时间）
- **任务需求**：按猫猫（Gemini）本轮指派，**只做基线恢复 + 只读摸底，不改业务代码**。
  第一步：确认分支与基准 commit、恢复 4 个被误删的前端测试夹具、跑 `npm test` 与 `.\scripts\check.ps1`
  建立全绿基线、盘点 `docs/` 现有文档与 devlog / COMMIT_HISTORY 的格式要求；
  第二步：针对主人 5 项完善 + 1 个 LAN 核心 Bug，把相关源码定位到**文件:行号**，
  打包成一份 `.md` 报告回传给 Gemini（它网页端读不到仓库，只能靠文件）。
- **执行过程**：
  1. 基线确认：分支 `feat/ux-refine`，HEAD `6e4b305`（父 `ec1c8de`）；`git status --short` 无输出。
  2. 恢复夹具：`git checkout -- desktop/frontend/tests/fixtures/{api,element-plus,wails-recorder,wails-stub}.mjs`，
     4 个文件回到跟踪版本，工作区保持干净且**没有产生任何改动提交**。
  3. `cd desktop\frontend; npm test` → **314/314 全过**（预期是 290，实际套件已增长到 314）。
  4. `.\scripts\check.ps1` 首跑：gofmt / go vet / vite build 通过，`go test ./...` 红在
     `internal/wgproxy` 的 `TestSocksUDPAssociateThroughFront`（8s 内三个公网 DNS 目标全无应答）。
     取证：单跑该用例 0.01s 通过；`go run ./cmd/udpprobe 127.0.0.1:10808 "223.5.5.5:53,1.1.1.1:53,8.8.8.8:53" 12`
     输出 "UDP OK: 会话内 3 个目标全部拿到应答，总耗时 720ms"（回包实际来自 `172.66.147.243`）；
     复跑 `go test -count=1 ./...` 与 `check.ps1` 全绿（`exit 0`）。定性为并发/环境偶发，非产品缺陷。
  5. 源码摸底（全部只读，逐条落到行号）：
     - `proxy/server.go:52-75` 是**唯一**的 allowLan fail-closed 拦截点（`!IsLoopback && !HasListenAuth` 直接拒绝构造）；
     - `proxy/handler.go:160`（SOCKS5 RFC1929）与 `576-578`（HTTP 407）**都没有回环例外**，
       即"节点配了账密后本机也必须带账密"是既定语义（主人所说"第一项"，不算 bug）；
     - 超长列表真凶：`NetworkView.vue:87-107` 的 `noAuthNames` 过滤条件只有 `!listenAuth`，
       **没有 active 判定**，把全部未配鉴权的订阅节点 join 进 `el-alert` 描述（148-156），
       无 `max-height`，把下方表单项挤出可视区；另有一条 `nodes.go:966` 的"部分节点激活失败"
       多行通知，配 `Notifications.vue` 固定 340px 宽、无 overflow 的通知栈；
     - 监听器重建链：`app.go:482-502`（`RestartAll` + `syncGlobalNodePort` + `syncRulesPort`），
       **保存路径是会重建的**；但 `globalport.go:408-421` 与分流端口同样走 `proxy.NewServer`，
       AllowLan 下缺鉴权时**静默起不来**（只进日志/status，不进那条红告警）——这是"本机也不通"最可能的真实链路；
     - 设置页 7 页签 vs 折叠区 5 页签的完整配置清单、重复项清单（前置 / 日志 / 测试参数 / 分流 / 订阅 UA / 主题通知 / 全局节点）；
     - 右键菜单：主列表已有 `menuplace.js` 的"量真实尺寸 + 夹视口 + 超限滚动"实现（`ContextMenu.vue:118-126 / 215-232`），
       日志菜单另有自建 `layoutLogMenu`（`BottomPanel.vue:321-362`）——故该项需复现条件，不能盲改；
     - 端口未分配：后端 `PortPending()==0`（`model.go:348`）、`UnassignNodePorts`（`nodeports.go:16-70`）、
       右键"释放端口"链路齐全，**唯一缺口是编辑对话框强制 required、不允许留空/0**（`NodeDialog.vue:272-286 / 408 / 516-530`）；
     - 局域网 IP：只有 `netutil.LocalIP()` 单值且**全仓零调用点**，无"列出全部网卡 IPv4"接口，
       完善 5 必须先新增后端接口（建议 `GetLanInfo`）。
  6. 产出报告：`PicoHop_源码摸底报告_T1.3.1.md`（放在主人会话目录 `chats\2026-11-26\new-chat\`，
     通过 present_files 交付，主人转给 Gemini）。
- **踩过的坑**：
  1. **`Measure-Object -Line` 的行号口径与 `Grep -n` 不同**（同一文件前者约 1026、后者到 1379），
     凡是引用"第 N 行"必须用 `Select-String` / `Grep -n` 的真实行号，否则报告里的定位全是错的。
  2. **`check.ps1` 的 UDP 用例会被用户机前置 xray 的偶发抽风带红**：判据不是"红一次就修代码"，
     而是"单跑 + `cmd/udpprobe` 独立探针 + 复跑全量"三步取证。本次三步都过，故不动代码。
  3. **`npm test` 的条数不能引用历史结论**：文档里写 290，实际已是 314；每次都要实跑再报数。
  4. **只读摸底也不能"顺手修"**：`docs/` 下没有任何业务代码改动，`git status` 只有本任务新增的两条文档记录，
     避免把"基线恢复"和"功能开发"混进同一个提交。
- **备注**：
  - **关联提交**：`docs(survey): 基线恢复并完成 5 项完善与 LAN Bug 的只读源码摸底`（COMMIT_HISTORY 第 096 条）。
  - 本轮**未改任何业务代码 / 测试 / 配置**，`main` 无新提交，未推送。
  - 遗留待拍板（已写进报告第 6 节）：右键菜单复现三要素、完善 4 的 `AllowLanAnonymous` vs `AllowLanAuthMode`、
    回环是否豁免鉴权、对话框置未分配时"先停用"是拦住还是自动停、`npm test` 是否并入 `check.ps1`。
  - 摸底结论对主人的 5 项有两条"预期修正"：完善 2 已有成熟实现（需复现而非重写）；
    完善 3 后端与右键都已支持，只差对话框放开 0。这两条能省掉一整轮无效改动。

# 阶段二：UX 完善与 LAN 修复（T2.x）

## 2.1 门禁加固

### 任务 T2.1 将前端单测并入 `scripts/check.ps1`

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28 04:05（北京时间）
- **任务需求**：猫猫（Gemini）拍板"立即把 314 条前端单测并入红绿门禁，彻底封死历史缺口"。
  要求：在 `check.ps1` 的前端检查段加 `npm test`，注意切目录/还原目录与 `$LASTEXITCODE`
  失败即退出；跑通并打印 314/314；同步更新涉及门禁说明的文档；原子提交 + 双文档登记。
- **执行过程**：
  1. 在 `scripts/check.ps1` 的 `Push-Location 'desktop/frontend'` 段内、`npm run build` 之后
     插入 `& npm test 2>&1 | Select-Object -Last 8 | Out-Host`，**先取 `$LASTEXITCODE`
     再 `Pop-Location`**（管道会吞退出码，这是本文件头注释里记过的老坑）。
  2. 失败清单新增 `'前端单测未全绿（npm test，见上方 vitest 输出）'`；成功行改成
     `gofmt / 前端构建 / 前端单测 / go vet / go test`。
  3. 同步 `README.md` 两处：环境段（"调的是 `npm run build` 与 `npm test`"）与测试段门禁说明。
  4. 实跑 `.\scripts\check.ps1`：vitest `# pass 314 / # fail 0`，随后 go test 15 个包全 ok，
     末行 `[check] ✅ 全部通过（gofmt / 前端构建 / 前端单测 / go vet / go test）`，exit 0。
- **踩过的坑**：
  1. **`npm test` 的输出是 TAP 风格（`# pass 314`），不是 vite 的 `Tests 314 passed`**：
     判据只能是退出码 + `# fail 0`，别去 grep "passed"，否则永远匹配不上。
  2. **顺序放在 vite build 之后**：前端单测里有夹具契约与 `dist/.keep` 相关断言，
     构建先过能把"构建坏"与"单测逻辑坏"两类失败分开。
  3. **`& npm test` 而不是 `npm.cmd`**：pwsh 下 npm 是 shim，`&` 走 PATHEXT 与手敲一致；
     写死 `.cmd` 会引入"终端能跑、脚本跑不了"的环境差异。
- **备注**：
  - **关联提交**：`chore(ci): 前端单测并入 check.ps1 门禁`（COMMIT_HISTORY 第 097 条）。
  - 主人的防弹窗纪律（`go test -c -o .cache\picohop_test.exe`）本轮**未套用到 check.ps1 的
    `go test ./...`**：那需要逐包编译到固定路径 + 逐包切目录执行，且同一路径复用存在
    "上一条包没产出 exe、跑到上上个包的陈旧二进制"的假绿风险（需先删文件再编译）。
    本轮先记进口径，取证类单跑（udpprobe 等）已按纪律改为固定产物，门禁改造待单独评估。
  - 现在"忘了跑前端单测"不再可能：门禁不绿就不许提交。

## 2.2 LAN 核心 Bug 根治

### 任务 T2.2 告警口径/端口诊断 + 允许局域网免密 + 本机回环免密

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28 06:40（北京时间）
- **任务需求**（猫猫拍板，主人授权）：
  1. 核心 Bug：告警只点名"已激活且缺鉴权"的节点；全局节点端口 / 分流端口的启动失败纳入同一诊断区，不再静默；告警与通知正文加 `max-height` + 滚动，杜绝撑爆面板；
  2. 完善 4：新增 `AllowLanAnonymous`（默认 false，显式打开才允许"非回环 + 无鉴权"构造），已配账密节点仍照旧鉴权；
  3. 回环免密：新增 `LanAuthExemptLoopback`（默认 false），开启后 SOCKS5 优先选 0x00、只发 0x02 的客户端仍走账密、HTTP 跳过 407 并剥掉 `Proxy-Authorization`；
  4. 两个开关必须通过**运行时 Options** 贯通到节点端口 / 全局端口 / 分流端口三处构造点，不污染 `config.Node`；
  5. 前端：两个新开关（免密要二次确认 + 常驻警示）、三行监听诊断、新开关参与脏检测与保存；单测覆盖。
- **执行过程**：
  1. `internal/config`：`Settings` 增 `AllowLanAnonymous`、`LanAuthExemptLoopback`（均 `omitempty`，默认 false）。
  2. `internal/proxy`：
     - 新增 `Options{AllowLanAnonymous, ExemptLoopback}`；`NewServer` 保留为 `Options{}` 的薄包装（既有调用点/测试零改动），新增 `NewServerWithOptions`；
     - 拦截判据改为 `!IsLoopbackListenHost(host) && !node.HasListenAuth() && !opts.AllowLanAnonymous`，报错文案补上"或在「网络设置」里显式打开「允许局域网免密访问」"；
     - `Handler` 增 `ExemptLoopback bool`；新增 `isLoopbackConn(conn)`（`net.SplitHostPort` + `netip.ParseAddr.IsLoopback`，解析失败一律按非回环）；
     - SOCKS5 方法协商：`Listen != nil && ExemptLoopback && isLoopbackConn` 时优先 0x00，客户端只发 0x02 则仍走 RFC1929；HTTP：免密时跳过 407 且 `head.Del("Proxy-Authorization")`；
     - `NewRoutedServer` 同样保留包装版，新增 `NewRoutedServerWithOptions`。
  3. `internal/app`：`proxyOptions()` / `proxyOptionsFrom(settings)` 两个换算函数；`nodes.go`、`globalport.go`、`rulesport.go` 三处构造点全部改走 WithOptions。`rulesport` 里持有写锁，用 `proxyOptionsFrom(a.cfg.Settings)`（不重新拿锁）。
  4. 前端：新增 `src/lanview.mjs`（blockedNames / inactiveUnauthCount / lanAlert / portDiagnostics / formFromSettings / isDirty / settingsFromForm / loopbackHintVisible），组件 `NetworkView.vue` 只渲染；
     - 两个新开关：免密走 `ElMessageBox.confirm` 二次确认（取消即保持关闭），开启态由 `lanAlert` 直接转成红色安全降级提示；
     - 「监听状态」三行诊断（节点端口 / 全局节点端口 / 分流端口），显示 `running` 或后端 `error`；
     - 告警正文 `max-height:150px; overflow-y:auto`；`Notifications.vue` 正文 `max-height:180px; overflow-y:auto`。
  5. 测试：`internal/proxy/lan_auth_options_test.go`（构造放行/拒绝、isLoopbackConn 表驱动、SOCKS5 免密三态、HTTP 407/非 407）、`internal/app/lan_auth_options_test.go`（设置→Options 接线、匿名是 opt-in）、`internal/config/lan_auth_options_test.go`（默认 false + JSON omitempty + 老配置回读）、前端 `tests/lanview.test.mjs`（11 条）。
- **踩过的坑**：
  1. **`Nice` 包装不能反着来**：必须"旧签名 = 新签名的薄包装"，否则 20 多个既有 `NewServer` 测试与 3 个调用点全要改签名，改动面翻几倍且容易漏。
  2. **`rulesport` 持有写锁**：那里若调 `a.proxyOptions()`（内部 `Settings()` 再拿读锁），就是"写锁里再拿同一把锁" —— 现写法在 Go 里不一定立刻死锁，但属于将来必炸的形态，所以单独给了 `proxyOptionsFrom(settings)` 纯函数版。
  3. **SOCKS5 免密不能简单"有 0x00 就选 0x00"**：只发 0x02 的老客户端（已经填了账密的系统代理/浏览器扩展）会因此被拒绝（0xFF），从"本机不通"变成"本机更不通"；所以只发 0x02 时仍按它选的走 RFC1929。
  4. **分流端口的真实现状（要报给猫猫做 T2.3 决策）**：`rulesport.go` 的虚拟节点（`rulePortVirtualNodeID`）**没有任何鉴权字段**，`ListenUsername/Password` 恒为空 → `Handler.Listen == nil` → SOCKS5 永远协商 0x00、HTTP 从不看 `Proxy-Authorization`。也就是说：
     - 局域网关着时它只听 127.0.0.1，匿名无害；
     - **局域网打开且没开匿名时，它一定被 `NewServer` 的审查 #22 拦下**（这就是之前"静默起不来"的那一半）；开了匿名才能起来，但起来就是**整段匿名**，没有"只回环"或"可选账密"的中间档。
  5. **没有真绑 0.0.0.0 做用例**：那会弹 Windows 防火墙授权窗（主人明令避免）。判据在构造层（放行/拒绝）与连接层（回环来源）已完全可证，三条 WithOptions 构造点由 `proxyOptions` 单测 + 代码路径覆盖。
- **备注**：
  - **关联提交**：`fix(lan): 告警口径与端口诊断收敛，新增允许匿名与回环免密`（COMMIT_HISTORY 第 098 条）。
  - 门禁：`.\scripts\check.ps1` 全绿 —— 前端 **325/325**（新增 11 条），Go 15 个包全 ok（`internal/app` 44s、`internal/proxy` 12.7s）。
  - 语义边界：`AllowLanAnonymous` 只放开"拦截"，**不取消鉴权**（有账密的节点仍校验）；`LanAuthExemptLoopback` 只影响来源为回环的连接，局域网设备永远要账密。
  - 未做（按猫猫的拆分留给后续）：`GetLanInfo` / 连接指南（T2.3）、设置页收敛（T2.4）、NodeDialog 端口 0（T2.5）、右键菜单排雷（T2.6）。
  - 已知遗留：`rulesport` 的"无鉴权"现状需要 T2.3 决定是否加"可选账密 / 仅回环"档；`npm test` 已进门禁，但 `go test ./...` 仍走随机临时产物（防弹窗纪律的逐包改造待评估）。


## 2.3 局域网连接指南 + 分流端口可选鉴权 / 仅本机

### 任务 T2.3：`GetLanInfo` + 局域网连接指南 + 分流端口三档补齐

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28（北京时间）
- **任务需求**：
  1. 分流端口不再是"要么匿名、要么被拦死"的两极：支持可选账密（`ruleListenUsername` / `ruleListenPassword`）与「仅本机监听」（`rulePortLocalOnly`）。
  2. 新增 `GetLanInfo()`：多网卡 IPv4 枚举（标出虚拟网卡、推荐一条）+ 三类端口（节点 / 全局 / 分流）的路由与鉴权明细，**不返回明文密码**。
  3. 前端「网络设置」加"局域网怎么连"指南：一句话讲清"端口 = 出口"、地址条（多网卡下拉 + 一键复制）、端口路由表（端口 / 用途与出口 / 可达范围与鉴权 / 一键复制三段），无端口时空态引导。
- **执行过程**：
  1. `internal/config`：`Settings` 增 `RuleListenUsername`、`RuleListenPassword`、`RulePortLocalOnly`（均 `omitempty`）；`Validate` 拦住"账密只填一边"。
  2. `internal/config/rule.go`：`RulePortHost()` 改为 `LocalOnly > AllowLan > 127.0.0.1` 三级优先；新增 `RulePortHasAuth()`（用户名密码都非空白才算配齐）。
  3. `internal/app/rulesport.go`：虚拟节点透传 `ListenUsername/Password`；`rulePortDigest` 纳入 `localOnly` 与 `auth=true|user|sha256(password)` —— 改账密或勾「仅本机」都会触发热重建。
  4. `internal/netutil`：`LanAddress{Iface,IP,IsVirtual,Recommended}`、`virtualIfaceKeywords`（vethernet/hyper-v/wsl/vmware/virtualbox/docker/tailscale/wireguard/zerotier/clash/meta/mihomo/utun/tap/tun/npcap/vpn/bluetooth/bridge 等）、`LanIPv4s()`（FlagUp、排除 loopback 与 169.254/unspecified）排序：推荐 > 物理 > IP 字典序。
  5. `internal/app/laninfo.go`：`LanEndpoint` / `LanInfo` / `GetLanInfo()`（只列 Active 节点、全局端口若 Enabled、分流端口若 Enabled）；`LanEndpointURL(kind,id,host,scheme)` 由**后端**拼带凭据的连接串（`url.UserPassword`），密码不出快照；`desktop/api_lan.go` 两个包装。
  6. 前端：`api.js` 加 `getLanInfo` / `lanEndpointURL`；`lanview.mjs` 加 `pickAddress` / `visibleEndpoints` / `endpointBadge` / `hostPortText` / `endpointCopyItems` / `endpointPurpose`，并把 `portDiagnostics` 的第三行扩展为"可为分流端口设置账密，或勾选「仅本机监听」"；`NetworkView.vue` 新增指南块（含空态、防火墙提示、虚拟网卡灰标、复制按钮 loading）；`SettingsDialog.vue` 域名分流区加「仅本机监听」开关 + 用户名/密码（未启用端口或勾了仅本机时禁用输入）。
  7. 测试：`internal/app/laninfo_test.go`、`internal/netutil/lanaddr_test.go`、`internal/config/ruleport_auth_test.go`；前端 `tests/lanview.test.mjs` 新增 7 条（诊断两条出路、pickAddress、visibleEndpoints、endpointBadge 四象限、连接串拼装、purpose、三字段不被吞）。
- **踩过的坑**：
  1. **`a.cfg.NodeByID` 不存在**：配置层只有 `Index(id)`，必须先查下标再取 `Nodes[idx]`（拿不到下标就不能读，避免 `idx=-1` 越界）。
  2. **密码不能进 `GetLanInfo`**：它整份 JSON 会到 WebView（顺手就能在 DevTools 里看到）。所以带账密的串单独走 `LanEndpointURL` → 前端立刻 `copySensitiveText`（TTL 自动清理），界面只显示用户名与占位。
  3. **`desktop` 层没有 `errAppNotReady`**：那个 sentinel 在 `api_subscribe.go` 是私有的 `errNoApp`，跨文件用不了；改用 `fmt.Errorf("应用尚未就绪")`，与其余 API 一致。
  4. **`url.UserPassword` 会替你转义**：用户名/密码里有 `@`、`:`、`/` 时不要自己拼字符串，否则粘贴进客户端会被截断。
  5. **`HostPortText` 要处理 IPv6**：`::1` 必须加方括号，否则 `::1:10811` 会被解析成别的地址。
- **备注**：
  - 关联提交：`feat(lan): 局域网连接指南与端口路由表，分流端口可选鉴权/仅本机`（COMMIT_HISTORY 第 099 条）。
  - 门禁：`.\scripts\check.ps1` 全绿 —— 前端 **332/332**（新增 7 条），Go 15 包全 ok。
  - 真实 `data\config.json` 零改动：SHA256 前后一致 `E670B85E…C1F31`（本轮只跑只读用例与构造层断言，不落盘）。
  - 分流端口的完整四象限：仅回环+免密（默认，安全）／仅回环+账密（可选）／局域网+账密（需两项配齐）／局域网免密（需全局开匿名）。全局未开 `AllowLan` 时恒绑 `127.0.0.1`。

## 2.4 设置页与折叠区信息架构收敛 + 双向直达 + 当前路由总览

### 任务 T2.4：消灭"两头跑"，把"现在什么样"和"去哪儿改"摆到同一屏

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28（北京时间）
- **任务需求**：
  1. 设置页去掉单字段孤岛页签（「订阅」只剩下载 UA），并入「运行与界面」；旧名 `subscribe` 仍可跳转。
  2. 打通双向直达：底部栏三个视图 ↔ 设置页对应 Tab（网络设置→前置/分流/更多、日志→日志策略、网站测试→测试参数；设置页→网络设置、设置页→实时日志）。
  3. 「前置与网络」里那句冷冰冰的"已移到底部栏"改成"当前状态摘要 + 一键过去"。
  4. 底部栏「网络设置」新增「当前路由总览卡」（系统代理模式 / 全局节点 / 全局前置 / 活跃端口），各格可点。
- **执行过程**：
  1. 新增 `src/overview.mjs`：`settingsTab()`（旧页签名映射，`subscribe → appearance`）、`frontProxyText()`、`rulesPortSummary()`、`globalNodeName()`、`routeOverview()`（四格 + action）、`quickLinks()`。全部纯函数，组件只渲染。
  2. `SettingsDialog.vue`：删掉 `subscribe` 页签，在「运行与界面」下新增「订阅下载 → 下载 User-Agent」分区（提示"每条订阅可在订阅管理里单独覆盖"）；打开时 `tab = settingsTab(ui.settingsInitialTab)`（两处）；「前置与网络」的搬家提示改成状态摘要条（局域网 / 起始端口 / 全局节点端口 / 本机回环免密）+「去网络设置改这几项」按钮；日志区加「查看实时日志」按钮；`blankSettings()` 补 `allowLanAnonymous` / `lanAuthExemptLoopback` / `globalNodePort` 默认值（摘要条要用）。
  3. `jumpToPanel(view)`：先 `ui.settingsDialog = false` 再置 `ui.bottomPanelView` —— 设置弹窗是 `append-to-body` 模态浮层，不关掉就会把底部栏整块盖住。
  4. `NetworkView.vue`：顶部加「当前路由总览」四格（模式格点击=开关系统代理、全局节点格点击=在列表里选中它、前置格=打开设置前置页、端口格=滚到端口路由表）+「快捷直达」三枚按钮（前置代理摘要 / 域名分流状态 / 更多设置）；`front` 通过 `api.getFront()` 拉一次。
  5. `BottomPanel.vue`：日志工具栏加「日志策略」按钮（→ 设置 `appearance`）；`SiteTestView.vue` 工具栏加「测试参数」按钮（→ 设置 `test`）。
  6. 测试：`tests/overview.test.mjs` 8 条（页签映射、前置摘要四态、分流摘要四态、全局节点名、总览四格取值与动作、分流模式、空态、快捷栏摘要）。
- **踩过的坑**：
  1. **`store.selectOnly` 不存在**：store 只有 `selectRow(node, ev)`（第二个参数是 Ctrl/Shift 修饰），传 `null` 就是纯单选 —— 不能凭印象调用不存在的 action，否则点"全局节点"那格静默无反应。
  2. **`settingsInitialTab` 是"一次性意向"**：打开时读完立刻清空；`subscribe` 若不做映射，合并页签后会落到第一页（用户看到的是前置代理），所以映射必须放在**读的那一刻**而不是保存时。
  3. **摘要条读 `form.*`**：`blankSettings()` 原本没有 `globalNodePort` 与两个免密开关，摘要会显示空白 —— 补默认值而不是在模板里写 `||` 兜底（后者会让"真的是 0"也变成占位文案）。
  4. **`GLOBAL_NODE_PORT_OFF` 变成僵尸导入**：上一轮改过取值来源后它就不再被用，留着会误导后来者以为还有一处"0 等于关闭"的判据。
- **备注**：
  - 关联提交：`refactor(ui): 设置页页签收敛与双向直达，网络设置新增路由总览卡`（COMMIT_HISTORY 第 100 条）。
  - 门禁：`.\scripts\check.ps1` 全绿 —— 前端 **340/340**（新增 8 条），Go 15 包全 ok。
  - 真实 `data\config.json` 零改动：SHA256 仍为 `E670B85E…C1F31`。
  - 为 T2.5 铺路的关键结论：后端**允许** `listenPort == 0`（`Validate` 对"未分配且未激活"直接跳过端口校验，`UpdateNode` 走同一条校验），唯一挡路的是 `NodeDialog` 的 `required` 与"激活时未分配"的报错文案。

## 2.5 节点端口置为未分配 + 运行态统一提醒

### 任务 T2.5：「未分配」从"后端允许但界面不让"变成完整可达状态

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28（北京时间）
- **任务需求**：
  1. `NodeDialog` 的本地端口允许留空 / 填 `0`（未分配），并提供一键「置为未分配」；未分配时跳过范围与占用校验。
  2. 运行中节点改成未分配时，保存前统一确认（列出会被连带停用的下游节点），提供「取消」与「停用并置为未分配」。
  3. 右键「端口置于未分配」对运行中节点同样先确认，全未运行则保持无打扰。
- **执行过程**：
  1. **先查隐患（Gemini 点名的那一条）**：`UnassignNodePorts` 原来是遍历 `a.servers[id]` 直接 `s.Stop()` —— **确认为裸停**。后果：以它为链式前置且正在运行的下游节点仍 `Active:true`、界面显示"运行中"，但上游端口已没了，下游每条连接静默超时。改为复用 `Deactivate(ids)`（它自己会做级联展开 + `stopNode` + 发"连带停止了依赖节点"通知 + 落盘），再清端口。级联口径只留在 `Deactivate` 一处。
  2. 后端补 `TestUnassignNodePortsCascadesToDependents`：A→B 链式前置，激活 B 会带起 A；对 A 置未分配后断言 ① A 端口归 0 且不激活 ② **B 必须不再 Active** ③ B 自己的端口保留 ④ `servers["n2"]` 已移除 ⑤ 终态过 `Validate`。
  3. 前端新增 `src/nodeport.mjs`（纯函数）：`listenPortValue`（空/0/负数/脏值统一归 0）、`isPendingPort`、`portRangeError`（未分配直接放行，越界文案自带"留空/0 = 未分配"）、`unassignImpact`（只算 `front === node.id` 且 `active` 的下游）、`bulkUnassignImpact`（多选时把"在跑的"与"会被连带停的"分开，且不重复列已选中的）、`unassignConfirmMessage`（统一文案）。
  4. `NodeDialog.vue`：去掉端口 `required`；`checkPort` 先判未分配（不再把 0 送去做占用探测）；加「置为未分配」按钮与「未分配（保存后暂不占用端口）」中性提示；保存时按归一后的 `listenPort` 做范围/占用校验（`listenPort === 0` 全跳过），`payload.listenPort` 直接写归一值；**保存前**若 `isEdit && listenPort===0 && 当前节点 active` 则 `ElMessageBox.confirm`（`appendTo: 'body'`，浮窗下同样挂到本窗 body），确认后先 `api.deactivate([id])`，停用失败则中止保存（避免"配置写未分配、实际还在跑"）。
  5. `ContextMenu.vue`：`doUnassignPorts` 先算 `bulkUnassignImpact`，有运行中节点才确认（同一套文案/按钮），取消则端口与运行状态都不动。
  6. 测试：`tests/nodeport.test.mjs` 6 条（归一表、范围校验、未运行不拦、运行中拦且只列运行中直接下游、确认文案三要素、右键批量不重复列下游）。
- **踩过的坑**：
  1. **`Deactivate` 会先 `Save()` 一次**：那一次落盘时端口还没清（配置仍是"有端口但未激活"），是合法的；清完端口后再保存一次。两次保存之间不能反过来（先清端口再停用会撞"未分配却激活"的校验）。
  2. **不能先判"有没有在跑"再决定要不要 `Deactivate`**：`Deactivate` 对没在跑的节点只是把 `Active` 清成 false，与"置未分配"的终态一致；先判反而会漏掉"Active 但 server 已挂"的中间态。
  3. **`unassignImpact` 只列 `active` 的下游**：把没在跑的也列出来，用户会以为要多停几个，反而不敢点确认。
  4. **右键批量不能把已选中的下游再算作"连带"**：同一批操作里它本来就在名单里，重复列会让确认框失真。
  5. **未分配提示不能用成功色**：它是正常状态而不是"设置成功"，用中性色（新增 `.cp-pending-text`），否则整行看起来像每次都在报"OK"。
- **备注**：
  - 关联提交：`feat(node): 支持端口置为未分配，运行态与链式下游统一确认`（COMMIT_HISTORY 第 101 条）。
  - 门禁：`.\scripts\check.ps1` 全绿 —— 前端 **346/346**（新增 6 条），Go 15 包全 ok。
  - 真实 `data\config.json` 零改动：SHA256 仍 `E670B85E…C1F31`。
  - 浮窗兼容：确认框显式 `appendTo: 'body'`（浮窗自身就是独立窗口，挂本窗 body 才不会跑到主窗口去）；取消路径**不触发任何写操作**，所以 `OpenFloatDialog` 的退出唤醒路径不受影响（它只在保存成功/关闭时回传）。

## 2.6 右键菜单被窗口切断：全路径排雷与根治

### 任务 T2.6：让菜单"永远完整露出"，而不是"估一下够不够高"

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28（北京时间）
- **任务需求**：按 Gemini 拍板的五步根治 ——
  1. `ContextMenu.vue` 主菜单与子菜单 `<Teleport to="body">`，统一 `position: fixed` + 高 `z-index`，免疫祖先 `transform` / `filter` / `will-change` / `contain: paint` / `overflow` 的裁剪与定位劫持；
  2. `menuplace.js` 升级为"优先上翻，超视口再压矮"两段式：装得下就往下弹、下方不够就整份翻到指针上方、上下单侧都略超才夹取；整屏装不下才 `top=margin + maxHeight=vh-2margin + 可滚`；
  3. 滚动态可见性：自定义 `::-webkit-scrollbar`（明暗两套变量）+ 上/下渐隐箭头提示条，滚到底自动消失；滚轮不穿透到底层表格；
  4. 子菜单以父项实时 `getBoundingClientRect()` 为锚点，超视口同样独立 `maxHeight` + 滚动提示，父菜单滚动即关闭/重算，避免悬空错位；
  5. 全仓 `@contextmenu` 普查：`BottomPanel.vue` 日志右键菜单也从"夹在矮日志框里"升级为 `Teleport to body` + 复用 `placeMenu`。
- **执行过程**：
  1. **重写 `src/menuplace.js`**：`placeMenu` 输入 `{x,y,width,height,viewportWidth,viewportHeight,margin,anchorTop}`，返回 `{left, top, maxHeight, scrollable, placement:'down'|'up'|'clamped'|'scroll', hPlacement:'right'|'left'|'clamped', shifted, flippedUp, naturalHeight}`；横向同样"右展不够则左翻，两侧都不够则夹"；`placeSubmenu` 改为接收父项**视口矩形** `itemRect`，返回 `{left, top, maxHeight, scrollable, placement, side, flipped}`；新增纯函数 `scrollHints`（`scrollTop/clientHeight/scrollHeight` + 1px 容差）给出 `{canUp, canDown, scrollable}`。
  2. **`ContextMenu.vue` 结构性改造**：整份菜单进 `<Teleport to="body">`，外面套 `.cp-menu-layer`（铺满视口、`pointer-events:none`）+ `.cp-menu-wrap`（承接 `left/top/max-height` 与 `pointer-events:auto`），内层 `.cp-menu` 才是滚动层（`@scroll.passive` 驱动提示条）；`menuStyle` 拆成 `wrapStyle`；`hints` 由 `scrollHints` 维护；提示条做 wrap 的绝对定位子元素（不能放进滚动容器，否则跟着内容滚走）；`onWheel` 恒 `stopPropagation`。
  3. **子菜单独立化**：`openMoveSub($event)` 现场取父项 `getBoundingClientRect()` 存 `anchorRect`，`placeSubNow()` + `watchEffect(flush:'post')` 重算；子菜单也变成 `.cp-menu-wrap.is-sub-wrap` + 内层滚动 + 自己的 `subHints`；父菜单滚动时子菜单直接收起（`refreshHints` 里 `moveOpen=false`），不做"跟着父项平移"这种会漂的补偿。
  4. **`styles.css`**：新增 `--cp-scroll-thumb` / `--cp-scroll-thumb-hover`（`:root` 与 `html.dark` 两套）、`.cp-menu-layer` / `.cp-menu-wrap` / `.cp-menu-wrap > .cp-menu`（`static`、`flex:1`、`min-height:0`、`overflow-y:auto`）、`.cp-menu-hint.is-top|is-bottom`（渐隐背景 + `pointer-events:none`）、`.cp-logs-menu.is-floating`（`fixed` + `z-index:4000`）；`.cp-menu.is-sub` 收掉老的 `right: calc(100% - 4px)` / `top:-6px` / `max-height:60vh`（全部交给行内 + `placeSubmenu`）。
  5. **`BottomPanel.vue` 日志菜单**：`logMenu` 状态改为视口坐标 `{left, top, maxHeight, scrollable}`，`layoutLogMenu` 改调 `placeMenu`，两遍测量用 `logMenuNaturalH` 缓存自然高度（第二遍不再读被压矮的 `offsetHeight`）；模板 Teleport + `is-floating`；另补 `pointerdown` 捕获监听——Teleport 出去后它不再是日志框子树，"点日志框即关"的旧路径失效。
  6. **测试**：`tests/menuplace.test.mjs` 按新语义重写（`y=645,h=543 → top=102/up`、`y=400 → top=150/clamped`、`y=690 → top=147/up`、`y=100 → top=100/down`、`h>vh-16 → top=8,maxHeight=685,scroll`、压矮回环判据、子菜单右/左/夹三档 + 上翻 + 超视口滚 + 缺锚点退化、`scrollHints` 四条）；新增 `tests/menu-teleport.test.mjs` 6 条结构判据（Teleport 存在且闭合、坐标来自 `placeMenu`、无 `menuStyle` 残留、提示条 DOM 与 `scrollHints` 绑定、`onWheel` 无条件吞事件、`openMoveSub` 取实时矩形、日志菜单 Teleport + `is-floating` + 外部点击关闭）。
- **踩过的坑**：
  1. **模板改到一半会"结构不闭合"**：外层 Teleport + wrap 插入后，组头菜单的旧 `<div :style="menuStyle">` 与两处 `</div>` 必须同步改，否则 vite build 直接报未闭合——先跑一次 `npm run build` 再往下改样式，比改完才发现省事。
  2. **滚动容器与提示条的层级反了**：提示条若放进 `.cp-menu`（滚动层）里，会随 `scrollTop` 一起滚走、贴不到边。必须"外层定位+裁切、内层滚动、提示条做外层的绝对定位子元素"三层结构。
  3. **子菜单的自然高度不能用 `offsetHeight`**：它被 `max-height` 压矮后 `offsetHeight` 就是小的，读它会掉进"压矮→再记→再算"的环。改用 `scrollHeight`（不受 `max-height` 影响）+ `>2px` 阈值双保险。
  4. **Teleport 之后"点外部关闭"失效**：日志菜单原来靠 `.cp-logs-box` 的 `@click` 关掉，浮到 body 上就不再冒泡到那个容器了。补 `window.pointerdown`（捕获阶段）判 `contains`。
  5. **测试里两个同样的 `watchEffect(measure)`**：重构时新旧各留了一份，每次渲染量两遍布局。删掉后保留唯一入口，注释里写明"此处不再重复挂第二个 effect"。
  6. **单测与 `npm run build` 同一条命令行跑会偶红**：`dist/.keep` 用例自己会删 `dist/.keep` 再构建，与外层 build 抢同一目录。分开跑即绿（门禁里本来就是串行的）。
- **备注**：
  - 关联提交：`feat(ux): 右键菜单 Teleport 化 + 两段式视口定位，根治被窗口切断`（COMMIT_HISTORY 第 102 条）。
  - 门禁：`.\scripts\check.ps1` 全绿 —— 前端 **362/362**（新增/重写 16 条），Go 15 包全 ok。
  - 真实 `data\config.json` 零改动：SHA256 仍 `E670B85E…C1F31`。
  - 浮窗兼容：提示条与菜单都在 body 上（浮窗本身是独立窗口，body 即本窗），不触碰 `OpenFloatDialog` 的退出唤醒路径（本轮无新增写操作）。
  - 全仓 `@contextmenu` 扫描结果（`desktop/frontend/src` 共 7 处命中，其中 4 处是可拦截入口/3 处是菜单自身的 prevent）：
    1. `components/NodeTable.vue:1429` `@row-contextmenu="onRowContextMenu"`（表格行，入口；菜单由 `ui.contextMenu` 打开）；
    2. `components/BottomPanel.vue:638` `@contextmenu.prevent="openLogMenu"`（日志框，入口，本轮改 Teleport + `placeMenu`）；
    3. `components/ContextMenu.vue:755 / 896`（两份菜单根节点自身的 `@contextmenu.prevent`，防止在菜单上再弹一层）；
    4. `components/BottomPanel.vue:662`（日志菜单自身 `@contextmenu.prevent`）；
    5. `App.vue:247 / 869`（`case 'contextmenu'`：键盘/脚本合成 `MouseEvent('contextmenu')` 的转发路径，不是独立菜单）；
    6. `ui.js:123 closeContextMenu` / `NodeTable.vue:1199`（关闭路径，非入口）。
   结论：真正会"弹出菜单"的入口只有 2 个（表格行、日志框），两者现在都走视口定位；无第三处遗漏。

## 2.7 文档对齐、正式产物验证与最终门禁封版

### 任务 T2.7：收口 —— 让仓库文档、正式产物、门禁三件事同时对得上

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28（北京时间）
- **任务需求**：
  1. 把 `docs/` 里上一任开发者留下的、与本轮重构产生出入的旧表述同步更新（重点：门禁不含 `npm test`、局域网强制鉴权无匿名档、本机回环强制账密、分流端口无鉴权/无仅本机、设置页存在独立「订阅」页签、右键菜单旧定位策略）；
  2. 正式产物编译验证：确认 `scripts/build.ps1` 内部无 `go run`，跑一次正式构建，核验 `dist\PicoHop.exe` 与 `dist\picohop-cli.exe` 干净编出、前端静态资源无遗漏；不启动带监听端口的二进制（不触发防火墙弹窗）；
  3. 补全 `devlog.md` 阶段二总览 + 主人验收清单，独立提交；
  4. 四重门禁与清洁度复核（check / check_history / config 哈希 / git 状态）。
- **执行过程**：
  1. **文档体检**：`Select-String` 扫 `docs\*.md` 与 `README.md` 的六类旧口径，命中并修正三处：
     - `docs/USER_GUIDE.md` §5 右键菜单表补上 `设为全局节点 / 端口置于未分配 / 移到分组 / 停止当前测试`，`移除所选` 补"级联停下游"；新增一段"菜单按真实尺寸决定落点、超视口才压矮 + 提示条"（T2.6 行为）；
     - `docs/USER_GUIDE.md` §7 从"四个标签页"改为实际的**六个**（前置与网络 / 测试 / 域名分流 / 运行与界面 / 快捷键 / 关于），局域网段重写为"默认只听本机 → 允许局域网 → 允许局域网免密（opt-in）→ 本机回环免密 → 三行诊断 + 怎么连地址条"，并补分流端口三档（跟随 / 仅本机 / 可选账密，只填一边拒绝保存）与"订阅页签已并入运行与界面"；
     - `README.md` 底部面板「网络设置」行补"路由总览四格 + 怎么连地址条 + 两个免密开关"；`docs/BOTTOM_PANEL.md` 同步网络设置与日志工具栏（「日志策略」、右键菜单 Teleport 化）。
     - 其余文档（`ARCHITECTURE.md`、`VERIFY_DISCIPLINE.md`、`TEST_SERVER_RECIPE.md`、`MIHOMO_MIGRATION.md` 等）逐项核对：**无**与本轮改动冲突的旧表述（它们不描述设置页页签、局域网鉴权档位与菜单定位策略），不动。
  2. **正式构建**：先 `Select-String -Path scripts\*.ps1 -Pattern 'go run'` —— `build.ps1` **零命中**（命中的是 `lint.ps1` / `test_e2e.ps1` / `ui_shot.ps1` / `test_panel_prefs.ps1`，本轮不跑它们）。随后 `.\scripts\build.ps1`：命令行版 `dist\picohop-cli.exe` 24.71 MB、图形界面版 `dist\PicoHop.exe` 36.8 MB（`-tags production`），前端 `desktop\frontend\dist` 四项齐全（`index.html` + css + js + `.keep` 占位）。全程只编译、不启动。
  3. **`devlog.md`**：补 `## 2.7` 章节 + 阶段二总览表 + 主人验收清单（下附）。
  4. **`COMMIT_HISTORY.md`**：索引追加 `| 103 |`，文末追加 `## 103` 详细章节（LF 保持、UTF-8 无 BOM）。
- **踩过的坑**：
  1. **`dist/` 是 gitignore 的，别手滑 `git add -f`**：`.gitignore` 第 10 行 `/dist/` 已覆盖两个 exe，前端产物另有 `/desktop/frontend/dist/*` + `!.keep` 两条；构建完 `git status` 仍是干净的（只有我改的文档），说明产物没被误纳入版本库。
  2. **`USER_GUIDE` 的"四个标签页"不能只改数字**：原表把「域名分流」「快捷键」整页漏了，只改"四→六"会让读者找不到分流端口三档的入口；必须按实际页签逐页重写。
  3. **改文档也要守住 LF**：`devlog.md` 尾部原本混了 3 个 CRLF 行（历史追加留下的），本轮用 Python `read_bytes/decode/encode` 整段写回，未整文件翻新行尾；`COMMIT_HISTORY.md` 仍是 0 个 CRLF。
  4. **验收清单必须能对上提交**：每一项都标到具体任务与提交哈希，避免"做过了但说不清在哪"。
  5. **`internal/wgproxy` 的 UDP 用例在本机偶发首跑红**（`TestSocksUDPAssociateThroughFront`：2.5s×3 没等到 DNS 应答，机器上前置 xray 占着 `::10808`）。按 T1.3.1 定的三步取证：不急着改代码，先复跑全量 —— 第二次全绿（该包 8.8s 通过），与历次一致，判为环境抖动而非回归。
- **备注**：
  - 关联提交：`docs(release): 文档对齐与阶段二收尾，正式构建验证 + 验收清单`（COMMIT_HISTORY 第 103 条）。
  - 门禁：`.\scripts\check.ps1` **复跑全绿**（前端 **362/362**、Go 15 包全 ok；首跑 `internal/wgproxy` 的 UDP 用例环境抖动红一次，复跑通过）；`check_history.ps1` = `OK 都在索引里`。
  - 真实 `data\config.json`：`E670B85E…C1F31`，与基线一字不差。
  - 分支：`feat/ux-refine`；`main` 未改动、未推送。

### 阶段二总览（T2.x）

| 任务 | 提交 | 内容 | 前端单测 |
|---|---|---|---|
| T1.3.1 | `0f82ec9` | 只读摸底 + 基线恢复（报告 + 5 项完善与 LAN Bug 的定位） | — |
| T2.1 | `8cbef78` | `npm test` 并入 `check.ps1`（门禁从 3 关变 4 关） | 314 |
| T2.2 | `1c327a0` | LAN 核心 Bug：告警口径 + 端口诊断 + 允许匿名 + 回环免密 | 325 |
| T2.3 | `b9f6551` | `GetLanInfo` + 局域网连接指南 + 分流端口三档鉴权 | 332 |
| T2.4 | `67dc5e7` | 设置页页签收敛 + 双向直达 + 路由总览卡 | 340 |
| T2.5 | `7c889a3` | 端口置为未分配 + 运行态/下游链统一确认（含级联停用修复） | 346 |
| T2.6 | `d1034d2` | 右键菜单 Teleport 化 + 两段式视口定位 + 滚动提示 | 362 |
| T2.7 | `1c897d5` | 文档对齐 + 正式构建验证 + 收尾封版 | 362 |
| T2.8 | `20fdd55` | 分组右键「删除订阅」走真链路（工厂函数坑）+ 归属文案 | 377 |
| T2.9 | 本次 | 节点表宽屏等比例铺满 + 网络设置去重/吸顶保存/常规窗口双栏 | 393 |

### 主人验收清单

**核心 Bug（1 项）**

| # | 问题 | 现在的行为 | 提交 |
|---|---|---|---|
| B1 | 开了「允许局域网」后本机也不通，告警只点名一部分节点，全局/分流端口起不来还静默 | 告警改为"已激活且缺鉴权"才点名；全局节点端口与分流端口的启动失败进同一诊断区；告警与通知正文可滚（不撑爆面板）；网络设置页三行监听诊断（节点端口 / 全局端口 / 分流端口） | `1c327a0` |

**五项完善（5 项）**

| # | 完善项 | 落地结果 | 提交 |
|---|---|---|---|
| 1 | 设置页与主界面折叠区"两头跑" | 设置页页签收敛（原「订阅」并入「运行与界面」），「前置与网络」改为状态摘要 +「去网络设置改这几项」；网络设置顶部加路由总览四格 + 三条快捷直达；日志「日志策略」、网站测试「测试参数」直达 | `67dc5e7` |
| 2 | 右键菜单被窗口切断 | 整份菜单（含子菜单）Teleport 到 body，统一 fixed + 高 z-index；"装得下→下弹 / 下方不够→整份上翻 / 单侧都超→夹取 / 整屏装不下→压矮+滚"；自定义滚动条 + 上下渐隐箭头，滚轮不穿透；子菜单按父项实时矩形定位 | `d1034d2` |
| 3 | 节点手动置为"未分配端口" | 编辑对话框端口可留空/填 0，附「置为未分配」快捷；未分配跳过范围与占用校验；运行中节点改未分配前统一确认（列出会被连带停用的下游，可取消） | `7c889a3` |
| 4 | 允许匿名局域网 | `allowLanAnonymous` 默认关、显式 opt-in（二次确认 + 常驻红色安全降级提示）；已配账密的节点仍照旧鉴权 | `1c327a0` |
| 5 | 网络设置页"开了之后怎么连" | 新增 `GetLanInfo`（多网卡 IPv4 枚举、三类端点）+「怎么连」指南（地址条 / 端口路由表 / 空态 / 防火墙提示）；含密码的地址点按瞬间才拼、不进 DOM | `b9f6551` |

**主动提优（4 项，不在原需求里）**

| # | 提优 | 为什么值得做 | 提交 |
|---|---|---|---|
| A | `npm test` 并入 `check.ps1` | 前端单测此前不在门禁里，红着也能过门禁 | `8cbef78` |
| B | 本机回环免密开关（`lanAuthExemptLoopback`） | 本机软件不想填账密、但局域网仍要账密的中间档；按连接来源判，不按监听地址判 | `1c327a0` |
| C | 分流端口四象限（跟随局域网 / 仅本机 / 可选账密） | 原先分流口恒无鉴权：局域网一开就整段匿名，或干脆静默起不来 | `b9f6551` |
| D | `UnassignNodePorts` 改走 `Deactivate` 级联停用 | 原实现裸 `srv.Stop()`，下游链式节点仍显示"运行中"却静默断流 | `7c889a3` |


### 追加轮复测清单（主人第二轮实测 → T2.8 / T2.9）

| # | 主人反馈 | 现在的行为 | 提交 |
|---|---|---|---|
| R1 | 组头右键「删除订阅（保留节点）」「删除订阅并删除节点」点了毫无反应 | 两个菜单项都真的执行：先弹确认框（写明"节点将移至手动节点"或"将删除 N 个节点"、在跑几个会先停用、几个下游前置改直连），确认后删除并刷新列表；同源的「移到分组」静默失效一并修好 | `20fdd55` |
| R2 | 宽屏/全屏下节点表格右侧空出约 1/3 白板 | 用户拖过列宽后，容器变宽会按各列现有宽度同比例放大、末列吃零头，总宽精确等于容器宽；容器变窄仍按最小宽度保底出横向滚动条；拖拽记忆与省略号渲染不受影响 | 本次 |
| R3 | 底部「网络设置」全挤在左侧窄竖条、总览卡与顶栏重复 | 删掉「全局前置」「活跃端口」两张重复卡；剩余状态收进一条吸顶工具条（右侧钉「保存」，未改动灰、有改动高亮 +「未保存」角标）；常规窗口 ≥760px 即左右双栏：左栏三开关一行 + 三行诊断 + 三个端口框一行，右栏「局域网怎么连」吃满宽度、端口表卡片内滚 | 本次 |

## 2.8 分组右键「删除订阅」无响应：工厂函数把点击整条吃掉

### 任务 T2.8：让两个删除订阅项真的执行，并把"节点去哪了"写进确认框

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28（北京时间）
- **任务需求**：主人实测发现组头右键的两个删除项点了毫无动静（无弹窗、无动作），节点右键「移除」却正常。要求查清根因、核实后端归属语义、修复并补单测。
- **执行过程**：
  1. **按链路逐段排查**（`NodeTable.vue:1195-1210` → `ui.js:120-125` → `ContextMenu.vue:712` → `store.js:888` → `api_subscribe.go:65` → `internal/app/subscribe.go:234`）：
     - 组头传入的 `group` 来自 `store.nodeGroups`，订阅组的 `id` 就是 `sub.ID`（`store.js:274`），所以"传了分组名而非订阅 ID"不成立；
     - `ui.openGroupContextMenu` 的字段与 `ContextMenu.menu` 一致，`closeContextMenu` 只把 `open=false`（`group` 仍保留），也不存在"关闭过早丢参数"；
     - `ElMessageBox.confirm` 在该文件里被其它项（清理已下架、重命名）正常使用，弹窗链路没断。
  2. **根因（文件:行号）**：`desktop/frontend/src/components/ContextMenu.vue:712`（改前）
     ```js
     const doGroupDelete = (alsoNodes) => run(async () => { … })
     ```
     `run(fn)`（同文件 `:406-411`）的语义是"传动作、返回包装函数"（先 `close()` 再 `await fn()`）。所以 `doGroupDelete(false)` 只**新建并返回**一个包装函数，模板 `@click="doGroupDelete(false)"` 拿到这个函数对象后直接丢弃 —— 函数体一行都没执行，连 `confirmTo` 都不会进。**同源 bug 还有一处**：`ContextMenu.vue:598` 的「移到分组」`(target) => run(…)`，点了同样是哑的。
  3. **后端归属核实**（`internal/app/subscribe.go:234-300`）：`DeleteSubscription(id, alsoNodes=false)` 会 ① 从 `Subscriptions` 里删掉该条；② 把 `SubID == id` 的节点 `SubID` 清空、`SubMissing` 归零；③ 把 `Group == id` 的节点 `Group` 清空。两类都落回最上面的「手动节点」组，节点配置与端口完全不动 —— 与 Gemini 的说法一致。`alsoNodes=true` 走 `DeleteNodes`（`nodes.go:638`）：先 `Stop()` 正在跑的，删完后把"前置指向被删节点"的其它节点前置改回「直连」。
  4. **修复**：抽出 `src/groupsub.mjs`（纯函数）：
     - `groupDeleteTargets(group, nodes)`：按 `subId === 订阅ID` 取"将被删的节点"，统计 `running`（按 `active`，含"点了激活但启动失败"的），并算出 `dependents`（`front` 指向被删节点、自身不在删除集合里的节点）；
     - `groupDeleteConfirmText({name,total,running,dependents,alsoNodes})`：保留节点模式写明"节点将保留并移至「手动节点」分组（配置与端口不变，之后不再随订阅更新）"，有在跑就补"会继续运行（端口不受影响）"；连同删除模式写明数量、`M 个正在运行会先停用并释放端口`、`K 个下游前置会改回「直连」`，空订阅写"目前没有节点"，不拼半句话。
     - `ContextMenu.vue`：`deleteGroup(alsoNodes)` 做实现，模板绑 `doGroupDeleteKeepNodes` / `doGroupDeleteWithNodes`（不带括号）；`doMoveToGroup` 改成普通函数（内部 `close()` 后调用真实动作）；成功通知区分两种结果（"含 N 个节点" / "N 个节点已移至手动节点"）。
  5. **测试**：`tests/groupsub.test.mjs` 10 条（目标集合、running 口径、下游去重、空 ID 不误删、非数组容错、两种文案三要素、空订阅、无附加信息时不拼多余半句）；`tests/contextmenu-wiring.test.mjs` 5 条结构判据（先剥注释再断言，避免注释里引用的旧写法把自己判红）：两个删除项必须绑不带括号的包装函数、`doMoveToGroup` 必须是普通函数、全文件不许再出现 `=> run(` 工厂、必须走 groupsub 判据、必须带 running/dependents。
- **踩过的坑**：
  1. **结构判据要先剥注释**：为了记录 bug，注释里原样引用了 `@click="doGroupDelete(false)"` 与 `(arg) => run(…)`，第一版直接把文件内容拿去断言 → 自己把自己判红。加 `stripComments`（HTML 注释 + 块注释 + 行注释）后才稳。
  2. **`run` 的两种用法极易混**：`const doX = run(fn)` 是"包装函数本身"；`(arg) => run(fn)` 是"造包装函数的工厂"。模板里带括号调用只对后者"看起来对"，实际永远不会执行。这条以后新增菜单项必须按住。
  3. **不能拿 `group.nodes` 数节点**：它是 `visibleNodes` 的子集（受筛选影响），而后端按 `SubID` 删全量。文案里的 N 必须来自 `store.nodes` 现算。
  4. **同一份文案不写两遍**：节点右键「移除」也走 `DeleteNodes`，但它的提醒是另一套（只删选中项），没有硬合并，避免把两种语义糊在一起。
- **备注**：
  - 关联提交：`fix(group): 分组右键删除订阅走真链路，写明节点归属与连带停用`（COMMIT_HISTORY 第 104 条）。
  - 门禁：`.\scripts\check.ps1` 全绿 —— 前端 **377/377**（新增 15 条），Go 15 包全 ok。
  - 真实 `data\config.json` 零改动：SHA256 仍 `E670B85E…C1F31`。

## 2.9 宽屏白板与网络设置挤成一条：铺满表格 + 去重收进吸顶双栏

### 任务 T2.9：节点表等比例铺满 + 「网络设置」去重复紧凑重构 + 右上角悬浮保存

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-11-28（北京时间）
- **任务需求**：主人实机复测提出两处排版痛点 —— ① 宽屏/全屏下节点表右侧空出约 1/3 白板，要求各列按比例铺满且不破坏拖拽列宽记忆与省略号；② 底部「网络设置」所有表单挤在左侧窄竖条、需要反复上下滚，总览卡里「全局前置」「活跃端口」与顶栏重复，要求去重 + 顶部单行吸顶工具条 + 右上角悬浮保存 + 常规窗口（≥760px）双栏。两项各自独立提交，最后重编 `dist\PicoHop.exe`。
- **执行过程**：
  1. **T2.9-A 表格铺满**（`columnfit.js` / `NodeTable.vue`）：
     - 先读清现状：`NodeTable.vue` 早有自适应体系（`fitColumnWidths` + `autoMode` + `ResizeObserver` 量容器），但**用户拖过任意一列后 `autoMode` 永久让位**，此后宽度只按 `store.columnWidths` 走；而拖拽记录的总宽通常小于窗口宽 —— 这正是右侧那块白板的来源（与"没做自适应"是两回事）。
     - 新增 `fillSurplusWidths({available, items, tailKey})`（纯函数）：总宽 **小于** 可用宽度才按各列现有宽度为权重同比例放大、尾列吃零头，总和精确等于可用宽度；总宽 ≥ 可用（含 1px 容差）一律返回 `null`，窄窗照旧横向滚动，绝不压窄用户拖过的列。`min` 作为线下限参与分配，脏数据/空集合/`available = 0` 都返回 `null`。
     - 接线（`NodeTable.vue`）：`fillWidths` computed（`autoMode` 时直接 `return null`，避免与自适应叠加产生 1px 抖动；权重取 `store.columnWidths ?? store.autoColumnWidths ?? c.width`）→ `watch` 后在 rAF 里 `doLayout()`；`widthOf` 在自适应尾列分支之后优先返回铺满结果；`minWidthOf` 在铺满生效时返回 `undefined`（同时给 `width` + `min-width` 会让 Element Plus 走弹性列分支，把算好的宽度再改一遍）。
  2. **T2.9-B 网络设置重构**（`NetworkView.vue`）：
     - 去重：模板不再铺四格总览，改由 `barCells` 只取 `mode` / `global` 两格（取值仍走 `routeOverview` 纯函数，不另开一套口径）；「全局前置」「活跃端口」两张重复卡删除。
     - 吸顶工具条：`.cp-net-bar` 是滚动容器 `.cp-net` 的直接孩子，`position: sticky; top: 0`；左侧两格状态 + 三条快捷直达，右侧 `margin-left: auto` 钉「保存」——未改动 `disabled` 低调，改动时加描边 +「未保存」角标；最底部旧保存行整块删除（`@click="save"` 全文件只剩一处）。
     - 双栏：`.cp-net-body` 默认单列，`@media (min-width: 760px)` 切 `minmax(0,1fr) minmax(0,1.05fr)` 两栏。左栏三开关一行（`auto-fit minmax(150px,1fr)`，每个开关带一句 11.5px 说明，局域网免密那句按状态变"需先开启允许局域网"/"安全降级"）+ 免密风险提示 + 三行监听诊断 + 三个数字框一行；右栏「局域网怎么连」不再 `max-width: 720px`，地址条 `flex:1 1 auto` 与「复制 IP」同行，端口路由表 `max-height:46vh; overflow-y:auto` 自己滚。
  3. **测试**：`tests/columnfit.test.mjs` 追加 10 条（总和精确等于可用宽度、比例保持、已铺满/超宽返回 null、1px 容差、`min` 兜底、单列吃满、空集合/`avail=0`/脏数据/`items=null`、无 `tailKey` 时末列吃零头、组件接线结构判据）；新增 `tests/networkbar.test.mjs` 6 条结构判据（重复卡已删 + `barCells` 只取两格、sticky 与容器 `padding:0`、保存只在工具条且仅一处、760px 双栏、三开关/三数字框、右栏吃满 + 表内滚 + 地址条与复制同行）。
  4. **门禁与产物**：`.\scripts\check.ps1` 全绿（前端 **393/393**，Go 15 包 ok）→ 独立提交 → `check_history.ps1` → `.\scripts\build.ps1` 重编 `dist\PicoHop.exe` / `dist\picohop-cli.exe`（只构建不启动）。
- **踩过的坑**：
  1. **Edit 把 JSDoc 开头撕掉了**：给 `columnfit.js` 插入新函数时，`old_string` 匹配到了 `fitColumnWidths` 的注释首两行（`/**` + 第一句），替换后 `:142` 留下一个孤立的 ` *`，整个模块 `SyntaxError: Unexpected token '*'`。因为 `clear_logs`、`nodedrag`、`NetworkView` 等一串测试都 import 它，表现成"331 tests / 323 pass"的假象，看着像大面积回归，其实是一处语法错。
  2. **模板里嵌套 `</template>`**：`NetworkView.vue` 有 `<template #append>秒</template>`，写文档/写判据时用 `indexOf('</template>')` 取模板片段会在那里被截断，导致"三开关只数到 2 个"这种假红。改用 `lastIndexOf`。
  3. **三个测试文件并发跑 vite build 撞 `ENOTEMPTY`**：`netport.test.mjs`、`speedlimit.test.mjs`、`keepdist.test.mjs` 都会跑构建，前两个往真 `dist` 里 `emptyOutDir`，并行时互相拆台 —— `npm test` 偶发红（门禁连红两次才定位到）。修法：新增 `tests/helpers/vitebuild.mjs`，把"只验证组件能编译"的两条改到**独占临时目录**；真正验证 `dist/.keep` 自愈的 `keepdist.test.mjs` 仍然构建真 dist（那是它唯一被测的契约）。修完 `npm test` 连跑两次 393/393、`check.ps1` 连跑稳定全绿。
  4. **`npm test` 的偶发红不能靠"再跑一次"糊过去**：同一份代码在终端连跑三次全绿、在 `check.ps1` 里连红两次，差别只是机器负载与并行时序。最后是按"哪个用例、什么报错"逐条抓日志才定到 ENOTEMPTY，而不是继续复跑赌运气。
- **备注**：
  - 关联提交：`feat(ux): 节点表宽屏等比例铺满；网络设置去重收进吸顶双栏`（COMMIT_HISTORY 第 105 条）。
  - 门禁：`.\scripts\check.ps1` 全绿 —— 前端 **393/393**（T2.8 后 377 + 表格 10 + 网络设置 6），Go 15 包全 ok；`.\scripts\check_history.ps1` 索引完整。
  - 正式产物：`dist\PicoHop.exe` 与 `dist\picohop-cli.exe` 重新编出（大小/哈希见 COMMIT_HISTORY 第 105 条）。
  - 真实 `data\config.json` 零改动：SHA256 仍 `E670B85E…C1F31`。
  - **已知遗留**：这两处都是排版改动，自动判据只能钉住"结构对不对"；真实观感（列宽比例、双栏在 760px 附近的折行、吸顶条在滚动时是否稳）要靠主人实机复测确认。

## 3.1 测速结果「串号」：编辑保存把上一颗节点的 396 / 3.78 写给当前节点

### 任务 T3.1：编辑保存不再覆盖测试结果（前端剥离 + 后端整族保留）

- **执行人**：豆包-DeepSeek-V4.1-Flash
- **时间**：2026-12-01（北京时间）
- **任务需求**：主人实测（当时仍在用原版）发现一条稳定复现的 bug —— 给几颗 Hysteria2 节点中**某一颗**测速（真连接延迟 396ms / 下载 3.78MB/s），随后去改**其它**节点的「端口跳跃间隔」，**每保存一颗，那颗节点的延迟与速度两列就被自动填上 396 和 3.78**。截图证据：手动节点组前 5 颗 hy2 节点（AWS-JP / SG 的直连与中转）全带 396 / 3.78，后 4 颗 SG188 仍是「—」。要求确认 `feat/ux-refine` 现有代码是否仍有，并修掉。
- **结论**：现有分支**仍有**（不是已被 T2.x 顺手修掉的老问题），根因横跨前后端两层，均已修。
- **执行过程**：
  1. **按链路定位**（`ContextMenu.vue:578` → `NodeDialog.vue:227` → `:457` → `internal/app/nodes.go:127`）：
     - 打开对话框走 `const full = await api.getNode(n.id)`，后端 `GetNode` 直接返回 `a.cfg.Find(id)` 的 `config.Node` 副本，测试结果族在 `internal/config/model.go:257-296` 全部带 `omitempty` —— **没测过的节点这些键整个缺席**，不是零值。
     - 复位只有 `Object.assign(form, blankForm())`，而 `blankForm()`（`NodeDialog.vue:55-110`）只列 id / name / protocol / … / wireguard，**一个测试结果字段都没有**。于是上一颗节点带进来的 `realMs` / `speedMBps` 既不被覆盖、也不被删除，**粘在表单上**。
     - 保存 `const payload = JSON.parse(JSON.stringify(form))` 把整份表单深拷贝回传；后端 `UpdateNode` 当年只在 141-149 行保留 `CreatedAt / StatsDay / UpBytes / DownBytes / LastUsed / Active`，注释写着「测试结果是节点属性，界面会单独更新，这里保留旧值」，**代码里一个都没做** → 送来的值被采信。
     - 三者串起来就是传染链：A 的 396/3.78 写进 B 的表单 → B 保存后自己也带上这两个值 → 再开 C 时继续粘过去（级联）。
  2. **修复（后端）** `internal/app/nodes.go` 的 `UpdateNode`：在 `n.Active = old.Active` 之后补齐**测试结果族整族保留** —— `LatencyKind / LatencyMs / RealMs / SpeedMBps / LatencyAt / LatencyFailed / SpeedAt / SpeedFailed / TestFailed / TestedAt / TestedAddr` 共 11 个字段，并写长注释说明「这起 bug + 前端剥离 + 后端不采信」两层各拦一道的理由。
  3. **修复（前端）**：
     - 新增 `desktop/frontend/src/nodeform.mjs`：`RUNTIME_TEST_FIELDS`（同样 11 个键）+ `stripRuntimeFields(node)`（返回摘掉这些键的**新对象**，不改入参）。文件头把 bug 现场与「为什么摘键而不是写零值」写全 —— 写零会与「真测出 0ms/0MBps」混在一起，且哪天后端放开保留逻辑时，零值就成了一次静默清空。
     - `NodeDialog.vue` 三处接线：① `import { stripRuntimeFields } from '../../nodeform.mjs'`；② `watch(visible)` 在 `Object.assign(form, blankForm())` **之前**加 `for (const key of Object.keys(form)) delete form[key]`（先删干净再赋默认值，直接掐掉「粘键」成因）；③ `const payload = stripRuntimeFields(JSON.parse(JSON.stringify(form)))`（复位补全之外的兜底，保证「编辑任何时候都不改测试结果」）。
  4. **测试**：
     - `internal/app/update_node_test_result_test.go`（新增）：`TestUpdateNodeKeepsTestResults` —— 造一颗「测过速」的节点（`realMs=396` / `speedMBps=3.78` / `LatencyKind=real` / 三个时间戳），payload 里把这些**全清零**、三个 `Failed` 置真、`TestedAddr` 清空，只把 `HopInterval` 改成 `30-60`；断言跳跃间隔真的改到、测试结果族一个都没被覆盖、写回配置后仍保留。**用 `git stash push -- internal/app/nodes.go` 实证未修复时红**（`realMs=0 speedMBps=0`、`kind=""`、三个时间戳归零、Failed 被置真、`TestedAddr` 被清空），`git stash pop` 恢复后绿。
     - `desktop/frontend/tests/nodeform.test.mjs`（新增 5 条）：剥离清单与 11 键逐一对齐；`stripRuntimeFields` 摘干净且**不动入参**、可编辑字段（`hopInterval` / `name`）原样保留；`null` / `undefined` / 字符串 / `{}` 一律原样返回不炸；组件接线结构判据（先剥注释再断言：复位必须 `delete form[key]` 且之后才 `Object.assign(form, blankForm())`、payload 必须过 `stripRuntimeFields`、旧写法「整份 form 直接回传」必须消失）；以及后端同向保留判据（`UpdateNode` 函数体内必须出现 7 个 `n.X = old.X`），把「两层各拦一道」钉成一条用例。
- **踩过的坑**：
  1. **旧用例靠「bug 本身」通过**：`TestNodeDialogGroupChangeExtractsSubNode` 把节点「做旧」（端口/备注/`LatencyMs=88`/`SpeedMBps=4.5`）只改了 `nodeByID` 返回的**副本**、没写回 `cfg`；它能断言「测速结论没被改掉」，靠的正是 `UpdateNode` 采信 payload —— 修复后该断言当场变红（`LatencyMs:0 SpeedMBps:0`）。修法不是放宽断言，而是**补写回**：把做旧后的节点落进 `a.cfg.Nodes`，让「对话框回传的 payload」等于「配置里那颗节点的真实样子」，断言才是在验 `UpdateNode` 的取舍。这条坑值得记：**一个断言如果依赖被测 bug，它就不是回归判据**。
  2. **结构判据必须先剥注释**：`nodeform.test.mjs` 的组件判据要断言「旧写法不许再出现」，而注释里为了记录 bug 原样引用了旧写法，第一版会自判自红；沿用 `tests/groupsub.test.mjs` 的 `stripComments`（HTML + 块 + 行注释）。
  3. **别把「测速字段」当普通可编辑字段处理**：它们在 `NodeView`（给界面看的）与 `config.Node`（落盘用的）两处都存在，但只有后者会经 `UpdateNode` 落盘。剥离清单只能按 `config.Node` 的 11 个键来，多剥（如 `speedError`）会误伤将来要在对话框里显示的字段，少剥一个就漏一条传染路径。
- **备注**：
  - 关联提交：`fix(node): 编辑保存不再覆盖测试结果，测速值不再串号`（COMMIT_HISTORY 第 106 条）。
  - 门禁：`.\scripts\check.ps1` 全绿 —— 前端 **398/398**（T2.9 后 393 + nodeform 5），Go 15 包全 ok。
  - 正式产物重编（`.\scripts\build.ps1`，零 `go run`）：`dist\PicoHop.exe` 38,593,536 B / SHA256 `16572E7D4256972F076CC254C5D1D915003F928282C018D7067EEEB42FE75D2F`；`dist\picohop-cli.exe` 25,909,760 B / SHA256 `1366C8F6D9128E6C337719C62B620C8C56DB8D99716355E44A24B06F63088DAC`。
  - 真实 `data\config.json` 零改动：SHA256 仍 `E670B85EF654AD355238467A979115F089C31E1935C7D0F921368561628C1F31`（构建前后各取一次，一致）。
  - **待主人实机复测**：测速一颗 → 连改三颗别的节点的跳跃间隔、逐颗保存 → 三颗的延迟/速度两列必须仍是「—」；已测过的节点互不改写；保存后重启列表仍一致。

## 3.2 主窗口缩放热区、网络设置工具条与节点批量编辑

### 任务 T3.2：恢复原生标题栏缩放、调整网络设置外观、批量更新节点的共同字段

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-01 02:49（北京时间）
- **任务需求**：保留窗口外沿的原生缩放，去掉标题栏下方多出来的上下拉伸区；美化底部「网络设置」黑色吸顶条；多选节点后在「端口置于未分配」与「移到分组」之间加入「批量编辑」。只显示含义与选项都兼容的共同字段，逐项勾选后才可修改；不展示服务器地址、远程端口、密码、本地代理端口、别名。测试只运行隔离的 Dev 版。
- **执行过程**：
  1. `nativeframe.mjs` 只关闭 Windows 有框主窗口内由 Wails 追加的 WebView 缩放热区；不改原生窗口样式，浮动窗仍照旧缩放。
  2. `NetworkView.vue` 用浅/深主题均定义的面板底色替换黑色回退，调整工具条的标签、状态、图标和焦点样式；吸顶位置、各直达入口和保存按钮保持不变。
  3. `ContextMenu.vue` 在多选时提供入口，`BatchNodeDialog.vue` 按后端字段交集组装表单。不同原值不拿首个节点来预填；确认后只发送节点 ID 和勾选项。后端比较字段语义与完整选项列表，按当前配置重验，校验通过后一次落盘；未勾项、订阅归属、测速和统计不参与回写。影响连接的字段更新后按现有逻辑重启相关运行节点。
  4. 新增 Go 与前端回归；用合成的两颗 Hysteria2 和一颗 VLESS 在独立 Windows 桌面跑 `PicoHopDev.exe`，核对原生命中点、两套主题、菜单顺序、禁用态、无效输入回滚与混选保存。
- **踩过的坑**：
  1. Wails 在 runtime ready 还会调用 `setResizable`；只改初始化时的一次状态不够，主窗口必须始终保留原生边框作为唯一缩放入口。
  2. Wails 的 WebView2 loader 会清空浏览器参数环境变量；隔离验收构建临时用应用级浏览器参数接入回环调试，验收完移除，最终产物不带调试入口。
  3. Hysteria2 单节点表单上有通用的 TLS 指纹、ALPN 控件，但当前出站不使用这两项；混选也不能因下拉名称相同就当成相同语义。订阅会刷回的字段不开放批量编辑，保留仍属本地设置的跳跃间隔、备注等。
- **备注**：
  - 关联提交：`feat(ux): 节点批量编辑与窗口交互修整`（COMMIT_HISTORY 第 107 条）。
  - `scripts/check.ps1` 全绿：前端 **405/405**，Go 测试、gofmt、go vet 与 Vite 构建通过。
  - `dist/PicoHop.exe`、`dist/picohop-cli.exe` 已重编，未启动正式产物。原客户端进程未重启，真实 `data/config.json` SHA256 仍为 `E670B85E…C1F31`。

## 3.3 双表列宽、批量编辑兼容性与监听连续性

### 任务 T3.3：补齐表头拖宽，并定位 10823 断流

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-01 03:46（北京时间）
- **任务需求**：核对所有支持协议及其变体的批量编辑字段；节点表除「类型」外的所有列（含可选列、最右列及后续列）和底栏「连接」七列均可在表头边界拖宽；追查删除、刷新、配置写入和监听重启的关系。
- **执行过程**：
  1. 两张表共用 `ColumnResizeHandle.vue`，拖动与键盘操作只改当前列宽，和普通表头点击排序、按住换序分开。手动宽度分别记忆，剩余空间由自动列分配；窄窗横滚，「连接」表头与数据共用滚动区和列宽。
  2. 按八种协议的实际出站语义和完整选项表取交集，覆盖 36 组协议配对及 TLS、Reality、Vision、传输、XHTTP、Hysteria2 跳跃/证书固定等变体。存在差异时隐藏字段，保存按当前选择重验，且只应用勾选项。
  3. 旧路径确认为 `BottomPanel.persist → SaveSettings → SetSettings → RestartAll → StopAll + Activate`，会关闭原监听及连接，不是热更新。正式日志的 02:20:58、02:21:18、02:24:20–23 均在 10823 重新就绪的同时出现快捷键注册，和该路径吻合；逐次触发动作没有日志可证。删除未激活节点或无关订阅没有无条件重启，列表刷新只读，未发现配置 watcher 或写回循环。首次隔离 Dev 在 02:37，晚于这批正式日志。
  4. 底栏布局改走专用原子写入，不再应用行为设置。整份设置保存保留最新布局，只在节点监听参数变更时重启，快捷键只在绑定变更时重注册。全局前置仅重启使用它的活动节点；全局及分流端口按实际监听、鉴权和所引用出站参数判断是否重建。
- **踩过的坑**：
  1. 隔离 WebView2 的 CDP 移动事件只给 `buttons: 1`、未标记 `button: 'left'` 时，虽然表头命中正确，后续移动却没有进入捕获的把手；补齐按键状态后，真实指针轨迹、指示线与松手落宽均通过。
  2. 仅比较导入查重键会漏掉 TLS、跳跃和已解析前置等真实生效参数；不能为了保连接而让这类修改不生效。反向也不能把备注、测速、统计当成网络变更。
  3. `config.json` 修改时间不是重启证据：统计落盘也会更新时间；判断断流以监听日志和同一条 TCP 流回归为准。临时恢复旧的无条件重启后，普通设置保存的不断流用例确实失败，修复版通过。
- **备注**：
  - 关联提交：`fix(ux): 扩展两张表的列宽调整并避免无关断流`（COMMIT_HISTORY 第 108 条）。
  - `scripts/check.ps1` 通过（前端 **403/403**，Go 测试、gofmt、go vet、Vite 构建）；用进程级 `GOFLAGS` 排除会使用宿主前置代理 10808 的独立实网用例 `TestSocksUDPAssociateThroughFront`。
  - 隔离 Dev 验证了节点 18 个和连接 7 个列宽把手、中间与尾列拖动、排序/换序独立、跨刷新恢复，以及连接表头随横滚对齐。同一 TCP 连接跨切页签、拖高、收起、设置保存、删除未启用节点和 WebView 重载保持可用；Go 另覆盖单节点、全局、分流三个入口和删除无关订阅。
  - 只构建未启动正式 GUI/CLI，Dev 产物已去掉临时 CDP 入口。正式进程 `F:\picohop\PicoHop.exe` 仍是 PID 17860（01:43:29 启动）；仓库 `data/config.json` SHA256 仍为 `E670B85E…C1F31`，未写正式配置或系统代理。

## 3.4 节点出口 IP 地区提示

### 任务 T3.4：出口 IP 先回显，悬浮查看国家和城市

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-01 04:14（北京时间）
- **任务需求**：不改现有节点出口 IP 检测结果；IP 显示后用 Go goroutine 补查地区，悬浮出口 IP 时在黑色气泡展示国家、城市或查询问题。
- **执行过程**：
  1. 保留 ipify 验证及逐行 `testDone` 事件。GUI 在回显事件发出后，按已测得的 IP 后台直连查 IPinfo；详情不再经过节点测试链路，不跟着测试批次取消，也不写入配置。CLI 行为不变。
  2. 按 IP 合并在途请求并缓存结果，最多 4 路并行，单请求 5 秒超时。快照按行当前 IP 取详情；旧响应、限流或详情失败均不能覆盖出口 IP。
  3. 「出口 IP」列接入深色气泡，独立提示正在查询、查询失败和缺失字段。隔离 Dev 用合成节点、回环接口和独立 Windows 桌面验证右键菜单、IP 先显示、同一次悬浮内更新、深色样式和关闭动作。
- **踩过的坑**：隔离验收第一次拿别名整格文本与节点名做精确比较，把拖拽把手字符也算进去了；改用别名文本元素定位，未改产品界面。
- **备注**：
  - 关联提交：`feat(test): 为节点出口 IP 添加异步地区提示`（COMMIT_HISTORY 第 109 条）。
  - 门禁前端 404/404，Go 测试、gofmt、go vet 与 Vite 构建通过；继续排除依赖宿主 10808 的独立实网用例 `TestSocksUDPAssociateThroughFront`。地区查询的 Go 用例通过 `-race`，另用示例 IP 单独验证默认地区接口确实返回国家和城市。
  - 已重编 `dist/PicoHop.exe`、`dist/PicoHopDev.exe` 与 `dist/picohop-cli.exe`，最终产物无验收接口和 CDP 入口。未启动正式版；在用客户端 PID 与启动时间、仓库配置哈希均未变。

## 3.5 编辑浮窗轻量化与关闭释放

### 任务 T3.5：先初始化再显示，关闭编辑窗时释放资源

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-01 19:20（北京时间）
- **任务需求**：降低编辑窗关闭后的常驻内存，同时避免冷启动时长时间展示空白窗口。保留现有表单、独立浮窗、拖出主窗口和附属层级；不扩大修改代理核心或主窗口刷新机制。
- **执行过程**：
  1. 先以干净基线 `87e1faa` 和三个未激活的合成节点测量：旧编辑窗关闭只隐藏，第二个 renderer 仍在。新增轻量 `FloatApp.vue`，复用 `NodeDialog.vue`，不挂节点表、底栏或主界面轮询；Element Plus 按表单实际依赖注册。
  2. 单次 `GetFloatContext` 读取协议、主题、前置说明、节点和订阅，不加载完整设置、日志或流量摘要。节点/订阅事件合并刷新选项且不覆盖未保存表单，编辑端 `refresh()` 不再进入主界面的完整刷新。
  3. 后端按窗口创建独立 session，先建隐藏窗口，表单异步初始化和 Vue DOM 更新完成后才显示；关闭先隐藏已填充的表单，再真正关闭窗口。12 秒未就绪或初始化失败会释放窗口、解除主窗口加载状态，并允许重新打开。旧会话的迟到回调不能关闭新会话。
  4. 保存防重入并拦截保存中的取消、原生关闭和 Alt+F4；端口建议/检查加代次校验。窗口操作先切入 UI 线程再取会话锁，避免 Wails 在 UI 线程退出时与后台窗口操作互相等待；退出时唤醒仍等待结果的调用。
  5. 隔离 Dev 在独立 Windows 桌面验证添加、编辑、双击保存、取消、关闭、十次反复打开、不同节点不串数据、八协议表单、明暗主题、拖出主窗口、owner，以及初始化延迟/失败/超时后的恢复。没有启动或重启正式客户端，也未使用真实节点。
- **踩过的坑**：
  1. `export { notify } from './notify'` 只有转导出，没有本地绑定；旧 `subscribeAll()` 收到后端通知时会报 `notify is not defined`。在独立基线复现后改为显式 import/export，并用真实 API 模块回调回归，不用全量 mock 掩盖问题。
  2. 不能持有会话锁等待 UI 线程：Wails 的 `ServiceShutdown` 本身就在 UI 线程执行。直接调用 Wails 退出、且编辑窗仍打开并处于 saving 状态的回归，35ms 完成退出。
  3. 旧测试把 10810 当成必空闲端口，实际上该端口由使用者的正式客户端监听。仅把不可达测试的目的端口改成 0，不再探测正式客户端端口；代理产品逻辑未改。
  4. 两处旧用例提前断言：`Testing()==false` 早于批末 `nodes` 事件；分流状态的「尚未开始监听」也不代表启动失败已落定。只修测试的同步条件，相关三条用例连续 100 轮通过，没有为通过测试修改业务状态机。
- **备注**：
  - 关联提交：`perf(editor): 轻量化编辑浮窗并在关闭后释放资源`（COMMIT_HISTORY 第 110 条）。
  - 同条件进程树快照，单位 MiB，依次为工作集 / Private Bytes：旧版关闭后 557 / 334，反复打开后 566 / 334；新版关闭后 453 / 275，十次开关后 460 / 275。renderer 由旧版关闭后仍为 2 个，变为关闭后回到 1 个。约节省 100MiB 工作集，不等于承诺使用者真实长时间运行的约 1GiB 能直接降到这一快照值。
  - 取舍：不再保留旧版约 11–14ms 的隐藏窗口暖打开。新版普通添加从点击到表单就绪约 245–276ms，编辑约 317–337ms；故障注入后的重试约 660ms。初始化慢时保持隐藏，不展示空白窗口。可见帧日志仅是 rAF 回调标记，不声称测到了物理首帧。
  - 共享 WebView browser/GPU 和缓存不强杀，也不保证关闭后立即清空全部缓存；故障注入/重试后快照为 484 / 312，但编辑 target 和原生窗口已销毁，renderer 仍回到 1 个。主窗口后台刷新和代理核心内存留待独立评估。
  - 最终前端 **410/410**、Vite、gofmt、`go vet -unsafeptr=false ./...`、13 个有测试的 Go 包通过；浮窗 lifecycle 的 `-race -test.count=5` 通过。全量 Go 门禁只排除依赖宿主前置端口的实网项 `TestSocksUDPAssociateThroughFront`，改用独立数据目录及落盘测试二进制运行。
  - 本地证据：`.cache/float-go-gate-final.log`、`.cache/float-final-frontend-tests.log`、`.cache/float-final-vite.log`；GUI 报告见 `.cache/batch-gui-69fa09863baf4e84b09e12474755b573/`，旧基线见 `.cache/batch-gui-786570709db04cc3a7e47d714cf55151/`。验收脚本 `.cache/batch-gui-dev-verify.ps1` / `.cache/float-gui-cdp.mjs` 需要临时 QA CDP 构建，最终产物不包含该注入。
  - 正式 GUI/CLI 只构建未启动；最终 Dev 已覆盖为无临时调试入口的构建。在用 `F:\picohop\PicoHop.exe` 仍为 PID 17860、01:43:29 启动，仓库 `data/config.json` SHA256 仍为 `E670B85EF654AD355238467A979115F089C31E1935C7D0F921368561628C1F31`。

## 3.6 新增节点身份串用修复

### 任务 T3.6：新增后改名不得影响已有节点

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-02 23:46（北京时间）
- **任务需求**：用户手动「添加节点」后，新节点和已有节点联动改名；定位真实原因，修复新增身份边界，不操作正在运行的正式客户端或在线配置。
- **执行过程**：
  1. 先只读核对运行文件、配置和相关日志。在用文件仍是旧构建（SHA256 `16572E7D…FE75D2F`），PID 17860、2026-12-01 01:43:29 启动。配置十条节点中有一对 HY2 / SOCKS5 共用 ID，连创建时间和激活标记也相同；日志的新增和后续改名、10823 重启与用户描述吻合。未打印或复制节点凭据到仓库。
  2. 在独立桌面的旧复用实现上复现：编辑合成 HY2 → 原生关闭窗口 → 点添加 → 表单仍带旧 ID → 改成 SOCKS5 保存 → 两条同 ID；再编辑新增行，`GetNode/UpdateNode` 按 ID 命中第一条，实际改了原节点。根因是原生关闭只隐藏，前端 `open` 仍为 true，后续 true → true 不触发表单初始化；后端新增又信任输入 ID。
  3. T3.5 的销毁重建已去掉窗口复用路径，本轮再在两端加身份边界：新增初值和统一 `api.addNode` 发送前剥离 ID、生命周期、订阅归属及统计；后端 `AddNode` 无条件生成独立 ID，锁内验唯一，自动分配端口不排除任何旧节点，端口探测后的提交点再校核 ID。
  4. 后端独立重置新增的激活、创建时间、最近使用、测速、流量和订阅来源，不靠前端自觉。遇到既有重复 ID，`UpdateNode` 明确拒绝编辑，不再静默改第一条；不会擅自改号或猜测前置、全局节点及规则引用。
- **踩过的坑**：
  1. 不能只修名称字段，也不能只随机一个新本地端口；真正作为索引的是内部 ID。不能把新增收到的旧 `Active=true` 和创建时间当成可信输入。
  2. UI 验收第一次等待原生关闭请求返回，但新实现已销毁该 WebView，CDP 上下文随之消失；改为先返回、再触发关闭，并以 target 真正消失为判据。该处只改验收脚本。
- **备注**：
  - 关联提交：`fix(node): 新增节点隔离身份并阻止重复 ID 误更新`（COMMIT_HISTORY 第 111 条）。
  - 新增 Go 用例修前全红，修后连续 20 轮、race 连续 10 轮通过，覆盖显式/自动端口、同一输入 ID 的 12 路并发创建、重命名独立、持久化，以及既有歧义 ID 编辑不写内存/磁盘。前端新增真实桥接和纯函数回归，总计 **412/412**；Vite、gofmt、go vet 和 13 个 Go 测试包通过，仅排除依赖宿主前置的实网项 `TestSocksUDPAssociateThroughFront`。
  - 隔离 GUI 双向实证：旧版报告 `.cache/batch-gui-4041313bf52e412cbeac43e5a40d7547/node-id-report.json` 有重复且改到原节点；新版 `.cache/batch-gui-a0cd526a80484e5b874acc3f58d35219/node-id-report.json` 新增表单为空、新 ID 唯一且未激活，改名后原节点仍保持原名。脚本为 `.cache/node-id-gui.mjs`；测试日志 `.cache/node-id-{gui-before,gui-after,frontend-tests,go-gate,vite,build}.log`。
  - 正式 GUI/CLI 与 Dev 已重编，最终产物不含临时 CDP 注入；未启动或替换正式版。仓库配置 SHA256 仍为 `E670B85E…C1F31`，在用 PID 与启动时间未变。
  - **未在线修复现有重复数据**。换新版不会自动拆开这对 ID；需先备份，再确认保留旧 HY2 身份及相关引用，仅给新增记录独立身份并清理继承状态。正式客户端仍会周期写盘，不能直接在线改文件；修复前避免对这对节点做编辑、批量或删除操作。

## 3.7 节点相邻链路只读审计

### 任务 T3.7：检查身份串用、克隆继承与过期操作的隐藏问题

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-03 00:00（北京时间）
- **任务需求**：在新增节点身份修复后，检查还有没有同类隐藏问题。用户确认本轮只读检查及隔离回归，不改业务代码、在用客户端、真实配置或系统代理。
- **执行过程**：
  1. 核对 `feat/ux-refine` 和干净工作区，追踪 `AddNode/CloneNode/UpdateNode/DeleteNodes`、批量选择器、订阅合并/刷新/删除，以及浮窗保存时的上下文刷新。当前 `main` 没有超出特性分支的本地提交，不更新远端。
  2. 在 `.cache/hidden-node-audit/audit_test.go` 编写七条审计不变量，通过 Go overlay 注入测试编译，不在 `internal/app` 创建文件。编译为 `PicoHopDevAudit.test.exe` 后在独立数据目录运行；所有监听仅回环，服务器/凭据均为合成数据，无实网节点请求。
  3. **发现一，克隆隔离不完整（major）**：`CloneNode` 复制 `SubID/SubMissing/NameFromSub`，订阅合并按远端身份只保留最后一个下标；克隆后刷新把仍存在的原节点误标下架，继续 `ClearMissingNodes` 实测删掉原节点。另一条回归确认克隆仍继承 `TestFailed/TestedAt/TestedAddr`，未测的副本会进入「移除测试无效项」名单。这是两个独立状态族的缺口，不能只清数值。
  4. **发现二，旧编辑快照恢复已删除归属（major）**：读取订阅节点作表单初值，删除订阅但保留节点，再仅修改旧快照备注并保存，`UpdateNode` 把旧 `SubID` 写回；订阅数为零，节点又指向已不存在的订阅。浮窗保存前刷新上下文不会合并或拒绝过期的表单。应使用版本/冲突检查或明确字段补丁，不把整份旧快照当最新配置。
  5. **发现三，迟到订阅刷新违背删除结果（major）**：回环 HTTP 假服务先阻塞刷新响应，删除订阅后再放行；刷新提交前没有锁内重查订阅是否仍存在，实测订阅数零却新增一颗带旧 `SubID` 的节点。应在提交点验证订阅身份和请求版本，删除后拒绝迟到结果。
  6. **发现四，装饰性保存仍断连接（major）**：分别只改别名、只改备注、完全不改再保存，`UpdateNode` 都无条件重启运行中的节点。回环 SOCKS 握手后的连接均收到 EOF，原监听服务已停止并被替换。此处应比较实际网络配置变化；不能只给删除/面板操作加防重启而漏掉普通编辑。
  7. **复核已知遗留，歧义 ID 防护不完整（major）**：单条 `UpdateNode` 已拒绝重复 ID，但批量选择器的 map 取最后一条，批量编辑仍成功改该条；删除按 ID 筛选，选择一个重复 ID 实测两条一起删除。仅在合成重复数据上验证，未操作现场那对节点；这不是新的重复 ID 生成路径，也不是本轮修复。
- **踩过的坑**：现有身份/分组/批量回归正常，不代表覆盖了这些跨操作序列。新增审计断言的失败是产品确实违反不变量，不应当成门禁偶发红或通过重跑掩盖；本轮没有修改产品实现来把这些断言刷绿。
- **备注**：
  - 关联提交：`docs(audit): 记录节点相邻链路的五类隐藏风险`（COMMIT_HISTORY 第 112 条）。只提交文档，不修业务、不重新打包、不推送。
  - 七条顶层审计连续十轮均复现（70 条顶层失败；装饰性保存含三个子场景），每轮从新合成配置开始。既有相关 Go 顶层回归 16/16、前端专项 17/17 通过。未声称全量门禁或 GUI 点击验收已重跑。
  - 证据：`.cache/hidden-node-audit/{audit_test.go,overlay.json,repeat-10.log,existing-go.log}`。重放：加载 `scripts/env.ps1`，`go test -c -overlay .cache/hidden-node-audit/overlay.json -o .cache/hidden-node-audit/PicoHopDevAudit.test.exe ./internal/app`，再以独立 `TEMP/TMP/PICOHOP_DATA_DIR` 从 `internal/app` 运行该二进制的 `-test.run=^TestHiddenAudit -test.count=10 -test.timeout=60s -test.v`；当前源码下预期退出码为 1。
  - 建议先防止误删/误更新，再补过期操作的提交校验与无关重启判断。克隆应独立为手动节点还是继续随订阅，需要修复时明确策略；现有重复数据仍需另行协调备份和维护窗口，不能在线猜测改号。
  - 收尾核对：文档 UTF-8 无 BOM、LF、无异常控制字符，`git diff --check` 和历史登记检查通过；前端输出保存到 `.cache/hidden-node-audit/frontend-17.log`。仓库配置 SHA256 仍为 `E670B85E…C1F31`，三个 `dist` 产物哈希均与第 111 条一致；正式客户端仍为 PID 17860、2026-12-01 01:43:29 启动，无 Dev 或审计进程遗留。

## 3.8 节点相邻链路修复与事务回归

### 任务 T3.8：隔离克隆身份，拒绝过期编辑和刷新，补全歧义 ID 防护

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-03（北京时间）
- **任务需求**：用户要求修复 T3.7 的五类隐藏问题，并明确订阅节点的克隆副本应独立为手动节点、仍留在原分组。遵守分支、文档、隔离测试和 Dev 启动约定，不修改正在使用的客户端、真实数据或系统代理。
- **执行过程**：
  1. **克隆隔离**：`internal/app/nodes.go` 在锁内分配唯一 ID，端口探测回来再次核对；副本取原 `GroupKey()`，清空 `SubID/SubOrder/SubMissing/NameFromSub`、激活、测试结论整族、统计和最近使用时间。深拷贝 TLS ALPN、WireGuard 配置及 DNS 列表，返回值也不与存储共享这些嵌套字段。提交时重新确认目标组存在，删除订阅不会顺带删除独立副本，只清理已不存在的分组引用。
  2. **编辑版本与原子提交**：新增 `node_edit.go`，桌面 `GetNode/UpdateNode` 使用带 `editToken/targetGroup/confirmUnassign` 的平铺 DTO；这些字段不落入配置。token 对配置及归属快照取 SHA256，但忽略流量、测速、Active 等运行态。保存持 `saveMu → mu`，先核对唯一性、版本、归属、目标组、端口和前置，再将字段编辑、提取/换组及确认后的未分配状态一次落盘；成功后才发布内存、摘取旧监听实例并在锁外停止。冲突或写盘失败不先停用、不先换组，窗口和输入保留。编辑原本未分配的节点不再自动填入建议端口。
  3. **刷新提交校验**：新增 `subscription_transaction.go`，请求开始冻结有效 UA 并分配递增序号；网络请求不持配置锁，提交时按相同锁序检查订阅仍在、该请求仍最新、URL/有效 UA/ViaProxy/Disabled 未失效、上下文未取消。后发请求优先，迟到成功和迟到失败均不能覆盖新结果；删除、来源设置变化和取消都不会恢复孤立节点或写入旧错误。订阅元数据、删除订阅及节点、清理下架节点共用原子配置提交。
  4. **无关保存不断流**：复用实际出站指纹，加上生效的本地监听地址、端口和鉴权；只改别名、备注或原样保存不重启节点、全局口和分流口。地址、凭据、监听鉴权等实际网络参数改变仍按需重建；不为避免断流而让新参数不生效。
  5. **歧义 ID 防护**：新增 `node_identity.go` 的定向唯一性检查，覆盖编辑、克隆、移动、批量、删除、激活及依赖、停用/未分配、测速写回、统计重置、前置解析、全局及分流引用；有歧义时在副作用前拒绝，前置候选也排除歧义节点及不安全依赖。只检查操作涉及的 ID，不因无关历史坏数据阻止正常节点。新增 `node_delete.go`，删除先构造配置并写盘，成功后才移除运行态和停止捕获的旧服务实例。
  6. **回归**：将修前七条审计提升为正式 `TestNodeLifecycle*`，补充版本冲突、运行态变化不误报、磁盘失败、依赖停用、深拷贝、网络配置生效和订阅乱序/删除/取消等场景。前端真实桥接与组件接线验证事务元信息保留、新增剥离、冲突传播，以及不再先调用 Deactivate 或二次 MoveNodes。
- **踩过的坑**：
  1. 克隆测试曾给 HY2 源节点人为塞入 WireGuard 指针，导致 `IdentityKey` 多出分隔段，与订阅返回身份不同；测试前提本身变了。改为在订阅克隆用例仅验证 TLS ALPN 拷贝，WireGuard 深拷贝另用真实 WG 类型合成节点测试，没有修改业务查重规则来迎合断言。
  2. GUI 脚本点击 `.el-select` 外层时 `aria-expanded` 仍为 false，并非产品无法换组；检查实际 DOM 后改点 `.el-select__wrapper`，未为脚本改产品交互。
  3. 曾额外收紧 `SetGlobalNode`，要求所指 ID 当场存在，导致三条既有 API 用例失败；暂存缺失引用原本是允许的，与本轮拒绝歧义不是一回事。撤除这项不必要的语义改变，保留实际使用入口的歧义校验，最终门禁通过。
- **备注**：
  - 关联提交：`fix(node): 修复克隆归属与并发保存并补全歧义 ID 防护`（COMMIT_HISTORY 第 113 条）。本地提交，未推送；不改写第 112 条在修前时点的审计结论。
  - 专项 **22 条顶层用例 × 10 轮全部通过**，同组 **race × 10 轮通过**；前端 **413/413**、Vite、gofmt、`go vet -unsafeptr=false ./...` 和 **13 个 Go 测试包**通过。测试均编译为落盘二进制、独立数据目录和回环服务，仅排除依赖宿主前置的实网项 `TestSocksUDPAssociateThroughFront`。日志：`.cache/node-fix-{special-10,race-10,frontend-all,frontend-special,vite,go-gate-final,build-final}.log`；Go 门禁脚本仍为 `.cache/float-test-gate.ps1`。
  - 隔离 Dev 在独立 Windows 桌面验证实际 Wails 平铺 DTO、零端口保存、旧表单冲突保留输入、独立克隆及刷新清理、提取事务、删除订阅后旧表单不能恢复归属；另重跑「编辑 → 原生关闭 → 手动新增 SOCKS5 → 改名」，新 ID 唯一且原名不变。报告分别为 `.cache/batch-gui-7bb5f9d63dff466d81b0334a57aaf878/node-lifecycle-report.json`、`.cache/batch-gui-0d2c51b99c854766848933f1fbefd0c6/node-id-report.json`，脚本为 `.cache/node-lifecycle-gui.mjs`、`.cache/node-id-gui.mjs`。没有宣称重做所有历史 GUI 视觉验收。
  - 最终构建去掉临时 CDP 入口，正式版只构建未启动：`dist/PicoHop.exe` / `dist/PicoHopDev.exe` 各 **38,865,920 B**，SHA256 `9DFBD300D8805C342785E94E9F5970C86C2890A05406E8FE94B67DA58F3C731E`；`dist/picohop-cli.exe` **26,024,448 B**，SHA256 `993E8DEE6E736CC34464BB34BFD9B76354B51A55B3D1DF6F63103210CF4A1D32`。
  - 在用 `F:\picohop\PicoHop.exe` 仍为 PID **17860**、**2026-12-01 01:43:29** 启动，未替换或重启；仓库 `data/config.json` SHA256 仍为 `E670B85EF654AD355238467A979115F089C31E1935C7D0F921368561628C1F31`，无 Dev/测试进程遗留。
  - **取舍与遗留**：旧表单遇到配置/归属变化明确拒绝，不自动合并覆盖；统计、测速或激活变化不造成编辑冲突。仅改名不重建 handler，因此既有连接的底层日志名可能沿用启动时名称，避免无锁改名造成 race。现场已有重复 ID **未在线拆分**，新版不会自动修复坏数据，仍需先备份并协调维护窗口；不能把本轮通过当成全应用零缺陷承诺。

## 3.9 用户手动清理历史重复 ID 后的只读复查

### 任务 T3.9：核对正式客户端的节点身份、引用与监听一致性

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-03 01:35–01:37（北京时间）
- **任务需求**：用户表示已手动处理历史重复 ID，要求复查。不修改正式数据、不触发保存/重载/启动/停止、不探测真实出站。
- **执行过程**：
  1. 先确认活动进程为 `F:\picohop\PicoHop.exe`、PID **12816**、**2026-12-03 01:33:27** 启动；同刻启动日志明确配置路径为 `F:\picohop\data\config.json`，避免误查仓库那份历史配置。运行文件 SHA256 与 T3.8 正式产物一致：`9DFBD300D8805C342785E94E9F5970C86C2890A05406E8FE94B67DA58F3C731E`。该次重启发生在本轮复查开始前，非本轮操作。
  2. 仅在内存解析正式 JSON，以区分大小写的字典核查：**10 个节点、10 个唯一 ID、0 个重复、0 个空 ID**。历史 ID `a6de424a1fe9f040` 只剩原 Hysteria2 节点一条，监听端口 10823、Active 为 true；SOCKS5 节点现使用独立 ID `7d784a2770b16faf`、端口 10825、未激活，不再共享旧身份。
  3. 核查节点前置、订阅来源、分组、全局节点、分流规则和默认动作：唯一一条节点前置指向有效且唯一的节点，没有自引用或环路；当前无订阅/订阅分组引用，全局节点为空且全局端口为 0；一条启用规则为 direct、默认动作为空（按现有语义直连），不存在遗留悬空 ID。本地节点端口没有重复。
  4. 间隔 1.2 秒再次读取，ID/协议/本地端口/前置/归属拓扑相同。被动枚举 PID 12816 的 TCP 监听，10810、10814、10823 与三颗 Active 节点一致，10820 为配置中的分流口；未连接任何节点或代理端口，也未从磁盘检查推断所有远端可达。
- **踩过的坑**：PowerShell 的 `@($null)` 会得到一个元素，缺失 subscriptions 字段的首次统计因此假报「一条空订阅」；改为先过滤 null 后复核，实际是 **0 条订阅、0 个空订阅 ID**。这是复查脚本的计数问题，不是产品缺陷，未据此修改配置。
- **备注**：
  - 结论：用户已清除原历史重复 ID，T3.8 的「现场尚待拆分」是当时状态，本次复查已更新该遗留的现状，不改写历史章节。
  - 关联提交：`docs(audit): 复核手动清理后的节点 ID 与引用完整性`（COMMIT_HISTORY 第 114 条）。仅文档本地提交，未推送；无业务改动，不重新测试构建或打包。
  - 未复制节点凭据或订阅链接进文档；只保存身份、计数与本地监听等必要结论。仓库 `data/config.json` SHA256 仍为 `E670B85EF654AD355238467A979115F089C31E1935C7D0F921368561628C1F31`；未改正式配置、系统代理、监听或活动进程。

## 3.10 节点浮窗分栏与连续编辑

### 任务 T3.10：改善新建、编辑节点的操作效率并保留安全边界

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-06 06:30（北京时间）
- **任务需求**：用户要求先推 Git 留基线，再实施已讨论的节点浮窗改进，遵守文档、分支和隔离测试纪律，不能影响正在运行的正式 PicoHop。本轮仅新建 / 编辑节点浮窗，设置界面不改。
- **执行过程**：
  1. 确认工作区干净后，按用户本次授权将 `aa14b3e97176b50ac7610fe42352cdd0ede2b3cc` 推送至 `origin/feat/ux-refine` 并用远端引用核对；`main` 不动、不合并。随后新增改动仅本地提交，未继续推送。开始时正式客户端为 `F:\picohop\PicoHop.exe`、PID 32500、2026-12-05 21:07:00 启动，未启动或控制它。
  2. `NodeDialog.vue` 沿用现有视觉语言，默认浮窗 1060×720：左侧本地管理、端口、分组、前置、备注与鉴权；右侧服务器和协议参数，860px 以下回单栏，主体保持一个滚动区、底部操作固定。HY2 跳跃参数前移，已配置的本地鉴权自动展开并标注。新增时本地端口为 0 的提示对齐后端原有「自动分配」语义；编辑时 0 仍为未分配，未改后端分配策略。
  3. 编辑提供「关闭 / 应用 / 保存并关闭」，新增提供「取消 / 添加并继续 / 添加并关闭」。后端 `UpdateNode` 返回实际提交快照的 `NodeEditSnapshot`，包含对应的新 token；不是保存后再读一次并发中的配置。应用后以该快照重建表单和未修改基线；添加并继续从空白表单开始，重新建议端口，先删旧键，不继承 ID、凭据、订阅或测试结果。
  4. `NodeTable.vue` 导出当前实际展示的节点行顺序，打开时冻结到本次浮窗；上一 / 下一不采用未排序的 `visibleNodes`，并跳过已删除或歧义 ID。切换先取目标快照再复位，读取失败保留输入。关闭、取消、Escape 与原生关闭通过当前表单判断未保存内容，重复请求只弹一次确认；原生关闭使用 session 事件，保存中拦截，应用退出强制清理不受确认阻塞。
  5. 新增 `editorflow.mjs` 管理可编辑值比较、导航名单和按协议字段校验；错误显示在字段旁并定位首错，后端冲突显示在窗内且不丢输入。初始化、随机端口、密钥与端口检查加代次 / 原值保护，迟到返回不能写入切换后的节点或隐藏的协议字段。后续表单刷新异常与已经成功的保存分开提示，避免误报保存失败。
  6. 只在内存记忆本次运行内浮窗尺寸 / 位置，按屏幕工作区夹取，不保存表单或凭据、不写配置、不恢复隐藏常驻 renderer。保持轻量浮窗初始化完成才显示、关闭销毁、不订阅秒级流量。全部 GUI 测试用独立 Windows 桌面、合成配置、Dev 后缀和回环调试地址；最终去掉临时 CDP 注入后重新构建。
- **踩过的坑**：
  1. 首错定位起初发生在 `saving=true`、输入框仍被禁用时，DOM 有错误但焦点落不上去；真实 GUI 断言复现后，改为 finally 解除禁用并等待 DOM 更新后聚焦。
  2. 给 FormItem 加 prop 却没绑定表单 model，会把已有非空别名误报为 `name is required`。截图审查发现后补 `:model="form"`、中文必填规则，初始化清理旧校验状态；新增源码回归修前红、修后绿，真实 GUI 验证切换到有效表单不残留错误。
  3. QA 搜索必须触发回车或失焦，单发 input 只是改搜索草稿；列头定位应为 `th.cp-col-name .cell`；隐藏新 WebView 的 documentElement 也可能尚未创建。分别修正验证脚本的实际操作与等待条件，未为脚本修改产品筛选、排序或显示时序。
  4. 最初把临时 `AdditionalBrowserArgs` 放进窗口选项而非应用的 WindowsOptions，QA 编译失败；移至正确位置后测试，最终整行撤除。race 需在 env.ps1 之后显式启用 CGO。退出验证首次用 PowerShell Get-Process，进程已退出时的静默查找仍可让 shell 返回 1；改用现有脚手架的 PID 存活检查，并直接验证 Wails UI 线程关闭路径，没有改产品退出逻辑来刷绿。
- **备注**：
  - 关联提交：`feat(editor): 节点浮窗分栏与连续编辑交互`（COMMIT_HISTORY 第 115 条）。本次新提交仅本地，未推送；基线推送是用户明确授权的独立步骤。
  - 前端基线 **413/413**，最终 **417/417**；Vite、gofmt、`go vet -unsafeptr=false ./...`、**13 个 Go 测试包**通过，仅排除依赖宿主前置的 `TestSocksUDPAssociateThroughFront`。浮窗 / 连续应用专项 **race × 10 轮**通过。Go 测试均先 `go test -c -o` 落盘再执行，TEMP / TMP / 数据目录隔离在 F 盘，不使用 `go run`。
  - 双向实证：临时恢复「返回旧 token」和「原生直接关闭」行为，两条回归分别因版本未更新和绕过未保存保护而失败，恢复实现后通过，记录 `.cache/editor-ux-negative.log`。新增辅助模块测试先红后绿，首错 / model 接线也有修前失败证据；未声称旧版原本具有本轮新增功能。
  - 最终 GUI 报告和截图：`.cache/batch-gui-9bbb23b44f75445f95c8a2cb00f8a2d9/editor-ux-report.json`；脚本 `.cache/editor-ux-gui.mjs`、`.cache/batch-gui-dev-verify.ps1`。覆盖两次应用、连续新增、未保存取消 / 丢弃、冲突保留输入、原生关闭与保存互斥、首错定位、八协议、明暗 / 560px、尺寸记忆、真实筛选降序导航、迟到端口 / 密钥无污染与无剪贴板写入、dirty / saving 浮窗仍打开时应用正常退出。结束前编辑 target 回到 0，未保留隐藏窗口。原生标题命中仍为 `12,2,1,10,11,15`。
  - 门禁 / 构建日志：`.cache/editor-ux-{frontend-final,go-gate,race,build-final,build-dev-final,gui-final3}.log`。最终正式与 Dev GUI 各 **38,879,744 B**，SHA256 `8A94366CC173A630A0B8E4321747032876BD398AD7345733C546C4D1024282B2`；CLI **26,024,448 B**，SHA256 `FC121384C8AA30FAD8770F28D5BF536774BF56BC021A1CFA3AE08DFBDDE4DD27`。只构建仓库 dist，不启动正式产物，不替换 `F:\picohop` 文件。
  - 收尾只读核对正式 PID / 启动时间及运行文件哈希不变，运行文件仍为 `9DFBD300D8805C342785E94E9F5970C86C2890A05406E8FE94B67DA58F3C731E`；仓库配置 SHA256 仍为 `E670B85EF654AD355238467A979115F089C31E1935C7D0F921368561628C1F31`。不把正式客户端正常统计写盘造成的配置变化当成本轮写入证据。
  - 范围与取舍：导航只纳入打开时实际展示的行，不包含折叠组或每组 200 条之外尚未「显示全部」的节点；打开后不随改名重排。尺寸 / 位置仅当前运行记忆，不跨重启落盘；多屏夹取有单元回归，未声称做过真实多显示器 / 混合 DPI 验收。本轮不改设置界面、不重新测量全进程树内存，也不宣称全应用零缺陷。

## 3.11 同中转账号的多线路导入判重

### 任务 T3.11：修复不同 SNI / Host 被视为重复节点，并保护订阅刷新语义

- **执行人**：ChatGPT 6.2 Sol
- **时间**：2026-12-10（北京时间）
- **任务需求**：用户反馈两个机场 VLESS 节点可以通过订阅使用，但手动添加会被重复节点检查拦截。两条链接共用服务器、端口和账号，SNI / WS Host 不同。继续遵守工作区、文档、Dev 测试纪律，不影响正在运行的正式 PicoHop。
- **执行过程**：
  1. 从干净的 `feat/ux-refine`、`ee3e0a3` 开始。只读核对正式客户端为 `F:\picohop\PicoHop.exe`、PID 32500、2026-12-05 21:07:00 启动；仓库真实配置哈希仍为 `E670B85E…C1F31`。沿分享解析 → AddNode → IdentityKey，以及订阅解析去重 → mergeSubNodes 追踪，没有请求用户机场或正式代理接口。
  2. 用虚构 UUID 和 `.example` 域名复现：第二条手动节点被误拦，订阅原文 / base64 / YAML 将两条线路压成一条，增量合并也把两个输入更新到同一记录。根因为原判据刻意省略 TLS 和传输层，实际上这些字段可以决定不同线路。
  3. 将判据移至 `internal/config/identity.go`，按协议纳入远端连接参数、排除本地和运行态，投影 JSON 后全量 SHA256；不记录明文凭据，不剥离密码空白。覆盖八种协议，不仅特判 VLESS 的两个字段；已知等价默认值保持相等，其他协议残留字段不能绕过去重。
  4. 订阅先按完整线路精确匹配；单账号在旧 / 新两边都只有唯一线路时，才回退更新原节点，保留 TLS / 传输正常调整时的本机设置。多线路歧义不猜测，保留精确对应，其余新增 / 标下架；外部归属只挡同一完整线路，不挡共享账号的另一路。
  5. 顺带实证自动端口的放锁窗口允许并发同线路重复提交：12 请求、十轮均生成 11–12 条记录。提交点补锁内重查后，只允许一条成功；新增阻塞端口探测的确定性交错用例，确认后来者明确拒绝且不改存储。
  6. 添加合成解析 / 手动写入 / 持久化 / 三格式订阅 / 刷新倒序 / 同账号线路扩展和歧义 / 真重复 / 默认参数 / 全协议参数回归。配置专项十轮和应用专项 **20 条顶层用例 × 10 轮 race** 通过；临时撤掉唯一账号回退，已有保留状态用例按预期失败，恢复实现后通过。
- **踩过的坑**：
  1. 完整 Go 门禁发现 `TestAllocPortRechecksCandidateBeforeCommit` 的「抢端口者」与新增请求原本是相同 SOCKS5 远端；新提交点查重正确拒绝后，该端口测试不再满足其单一前提。将新增请求的远端端口改为 2，保留本地端口争用与原断言不变，没有放松产品检查或靠重跑刷绿。
  2. 不可直接把共享判据改细就结束：撤掉订阅的唯一账号回退后，旧的正常刷新状态保留回归实测变成新增一条、旧节点下架，负向验证钉住这条边界。
- **备注**：
  - 关联提交：`fix(import): 区分同中转账号的不同线路并补齐并发查重`（COMMIT_HISTORY 第 116 条）。一个任务一个本地提交，未推送，不动 `main`。
  - 红灯证据：`.cache/route-identity-red-{config,app,concurrent}.log`；专项证据：`.cache/route-identity-{config,app,race,negative-fallback}.log`。所有 Go 测试先编译为 F 盘二进制再执行，TEMP / TMP / 数据目录隔离，未使用 `go run`。
  - 最终 gofmt、`go vet -unsafeptr=false ./...`、**13 个 Go 测试包**、前端 **417/417** 与 Vite 通过；应用非 race 专项同样 **20 条顶层用例 × 10 轮**通过，仅跳过依赖宿主前置的 `TestSocksUDPAssociateThroughFront`。日志 `.cache/route-identity-{go-gate-final,frontend,app,config,race}.log`。初次失败日志 `.cache/route-identity-go-gate.log` 保留，未以重跑掩盖前提问题。
  - 正式 / Dev 重新打包，GUI 均只构建未启动：`dist/PicoHop.exe` / `dist/PicoHopDev.exe` 各 **38,887,936 B**、SHA256 `CB225129B462BD2DA2B83D1896796FB8278F84EEEDB69446EFFBAD6123C98F64`；`dist/picohop-cli.exe` / `dist/picohop-cli-dev.exe` 各 **26,027,008 B**、SHA256 `5C811479E231A9D8EA38B436B2E27BA47AF3C63F1AC11D84C09A48F31ACA2FD6`。构建日志 `.cache/route-identity-build{,-dev}.log`。
  - 新打包的 Dev CLI 在 `.cache/route-cli-smoke-be66d20b3ec546618809de4b4e165efa` 隔离数据上实跑：两条线路导入成功、ID 独立、SNI 正确；第三次重复导入失败且配置哈希不变、全部未激活。重放脚本 `.cache/route-cli-smoke.ps1`、日志 `.cache/route-identity-cli-smoke.log`。没有启动 GUI、连接机场、写剪贴板或操作用户桌面。
  - 收尾正式程序仍为上述 PID / 启动时间，运行文件 SHA256 `9DFBD300D8805C342785E94E9F5970C86C2890A05406E8FE94B67DA58F3C731E` 不变；仓库真实配置仍为 `E670B85EF654AD355238467A979115F089C31E1935C7D0F921368561628C1F31`，无 Dev / 测试进程遗留。没有访问正式配置或系统代理设置。
  - 范围：只修导入 / 订阅身份判断和同链路并发，不改实际连接引擎 / GUI 布局 / 系统代理；没有真实机场连通性或出口地区结论，也不自动改写历史现场节点。
