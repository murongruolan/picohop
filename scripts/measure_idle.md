# Windows 空闲采样与 Tsubasa 验证

2026-12-26，同机、空配置、无代理流量，基线 `a80a87c`。两次均使用 `-Dev` 的 production 构建，避免唤起同机正式版。主窗口与托盘阶段分别静置 15 秒，随后每秒取一个样本，共 5 个，单位 MiB，表内为均值。只计本次 PID 和它派生的 6 个 WebView2 进程。

| 阶段 | 进程 | 工作集（前 → 后） | 私有提交（前 → 后） |
| --- | --- | --- | --- |
| 主窗口 | PicoHopDev | 47.13 → 43.64 | 27.63 → 24.96 |
| 主窗口 | WebView2 | 353.80 → 322.29 | 197.60 → 109.54 |
| 托盘 | PicoHopDev | 52.00 → 49.80 | 26.22 → 24.96 |
| 托盘 | WebView2 | 363.42 → 332.41 | 195.45 → 107.82 |

工作集汇总可能重复计算共享页，私有提交不等于驻留物理内存。短时测量不代表长期运行或大订阅负载。此轮采样之后的改动只涉及代理启动、测试及清理路径。

在对应版本分别构建。基线没有测量脚本，可从新版本取同一脚本放入基线工作树 `scripts`。脚本会新建隔离目录，输出 `samples.csv` 路径，退出时只终止自身启动的开发版。`Label` 仅标记数据，不会切换代码。

```powershell
$env:PICOHOP_DATA_DIR = "$PWD\.cache\idle-build\data"
./scripts/build.ps1 -Dev -Gui
./scripts/measure_idle.ps1 -Label after  # 基线用 before
```

## Tsubasa

`tsubasa://PASSWORD@HOST:15300?ip=10.9.0.0%2F24&obfs=tls#NAME`。支持 `tls`（默认）和 `none` 前缀。链接保存原始 CIDR；若填写网段地址，运行时取网段内第二个主机地址以满足 312.25 校验。服务端分配了具体客户端地址时应直接填写该地址。

按 PicoHop 同目录、`F:\yamabiko\yamabiko-312.25-windows-amd64`、PATH 查找 `yamabiko.exe`。每个出口独立启动纯代理进程，PicoHop 的固定混合端口通过回环 SOCKS5 连接它。只支持 TCP 转发、不支持为该节点再配置前置。TCP 测试通过该出口连接真连接测试 URL 的主机和端口，不直接探测 UDP 服务端的 TCP 端口。

在已创建的隔离目录中设置 `$env:PICOHOP_TEST_YAMABIKO='1'`，加载 `./scripts/env.ps1` 后执行 `go test -count=1 ./internal/proxy -run Tsubasa -v`。真实程序测试使用不可达的回环出口，验证等待握手期间取消及清理；双实例 SOCKS5 回显由测试进程模拟，不验证真实远端服务。切勿把真实凭据或数据目录副本提交到仓库。
