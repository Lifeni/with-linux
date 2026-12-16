# progress.md — with-linux 进度与验证记录

> 截至 v0.6.0 的逐里程碑历史记录见 [`../archive/progress.md`](../archive/progress.md)；本文件记录 M50 起的实现、验证与发布过程。
> 计划见 [`plan.md`](plan.md)，调研结论见 [`findings.md`](findings.md)，已知限制见 [`known-issues.md`](known-issues.md)。
>
> 历史正文中的 `PLAN.md` / `PROGRESS.md` 对应 `../archive/` 下的归档记录，`FINDINGS.md` 对应当前 `findings.md`。

## 2026-12-12 · M50：代码审查可靠性与文档结构整改

### 实现

- Caddy 域名收集先对 JSON 对象键排序再遍历，数组保持原顺序；多个 server/route 分支刷新时不再因 Go map 随机迭代改变域名列表。
- Command Code 的 whoami 后三个计费请求改为并行，单轮共享 20 秒预算；任一认证/权限错误仍按硬错误整体失败，成功与重试语义不变。
- Docker 日志改为有界尾读：最多消费 64 MiB、保留末尾 4 MiB；非 TTY 尾读若从流中间开始，先寻找第一个完整多路复用帧，找不到则不输出半帧；TTY 尾读丢掉首个不完整行。最终优先按完整行裁剪到 256 KiB，单个超长行保留末尾。
- 系统磁盘统计补充 `hd*`、`xvd*`、`md*`、`nbd*`；挂载文件系统补充 `zfs`、`bcachefs`、`ntfs3`、`fuseblk`、`udf`、`iso9660`。
- 应用每帧只调用一次 `contentLines`；Docker/Caddy 弹窗拆到 `modal_docker.go` / `modal_caddy.go`，监控服务视图拆到 `view_services.go`；新增 `internal/provider`，两个用量提供商共用文案、倒计时与快照状态。
- 完整产品章程移入 `docs/product/charter.md`；根 `AGENTS.md` 压缩为项目卡、关键不变量、工作流、常用命令和文档地图；新增 `docs/development/workflow.md`、`SECURITY.md`；工作记录改为 `docs/work/plan.md` / `findings.md` / `progress.md`，并同步索引、相对链接与代码注释。

### 验证

- `gofmt -l .` 无输出；`go mod tidy -diff` 无差异；`go vet ./...` 与 `git diff --check` 通过。
- `go test -count=1 ./...` 与 `go test -shuffle=on -count=1 ./...` 全部包通过，包括新增 `internal/provider` 测试。
- 5 秒 fuzz：`FuzzDecodeLogs` 执行 28,595 次、`FuzzReadLogTail` 执行 42,273 次，均无失败。
- `CGO_ENABLED=0` 的 `linux/amd64` 与 `linux/arm64` 构建通过，`file` 均报告 `statically linked`。
- 构建并覆盖安装 `dist/with-linux_0.6.0_arm64.deb`：`dpkg-query` → `0.6.0 arm64 install ok installed`，`wl --version` → `wl 0.6.0`；deb SHA-256 为 `bde2fa588bbf03c02e701aa9b720c2a6cea85b80a0c05df4ba0df9fa9dd84af7`，`/usr/bin/wl` 与 `dist/pkg/wl-linux-arm64` 同为 `5c75139b8220460c85483bffaf395c229e5ec37c777113681e65d95a9b9b41fe`。
- 120×40 真实 TTY（临时 `XDG_CONFIG_HOME`）：主页、帮助、设置、Docker 列表与只读日志、Caddy 状态与 Caddyfile 只读视图均可打开，`Esc` 可关闭弹窗；最终 `wl-preview` tmux 会话保持运行在主页。
- 文档检查：11 个 Markdown 文件、44 条相对链接全部可达；`docs/` 除约定的 `README.md` 外均为小写短横线；`AGENTS.md` 为 7,565 字节，低于 24 KB 目标。
- `go test -race` 未在本机运行：RK3588 的 39 位用户地址空间不满足 race 运行时要求，继续由 GitHub Actions 的 amd64 runner 覆盖。
- 本次未 commit、未 push、未打 tag，未修改版本号。

## 2026-12-16 · Docker 弹窗选中与日志绑定修复

### 实现

- Docker 弹窗选中状态由列表下标改为稳定容器 ID：首次打开且列表出现时自动选第一项；刷新与切换排序保持同一容器；选中容器从成功快照中消失后清空 ID、禁用自动选择且不回落到第一项；应用非空过滤选首个匹配项，清空过滤保留原选中 ID（若仍存在）。
- `[启动]`/`[停止]`/`[重启]`/`[日志]` 与日志刷新只使用精确选中的容器 ID；无选中时详情区显示「未选择容器」并隐藏这些操作按钮，保留 `[刷新]`/`[关闭]`；键盘选择在无选中状态下显式选择首/末项。
- 抽出 `dockerListWindow` 供列表渲染与鼠标命中共用，按 `bodyIdx - 3` 映射到可见窗口中的容器下标；超长容器名截断后即使整行文本相同，也不再点错行。
- 日志标题、日志 `[刷新]` 与日志模式 `r` 统一绑定 `monitor.DockerLogsState().ID`；标题容器名按日志 ID 从原始 Docker 快照查找，找不到时回退短 ID；`[返回]` 时若日志容器仍在当前列表则恢复选中，否则清空并禁用自动选择。

### 验证

- `gofmt -l .` 无输出；`go mod tidy -diff` 无差异；`go vet ./...` 与 `git diff --check` 通过。
- `go test -count=1 ./...` 与 `go test -shuffle=on -count=1 ./...` 全部通过，新增/更新覆盖：首开自动选中、刷新重排与切换排序后保持 ID、容器消失不回落、长名称截断同名行点击、滚动窗口 `rows.start > 0` 点击、过滤/清空过滤行为、日志 ID 固定刷新以及返回列表恢复/清空选中。
- 独立只读子代理复审代码：未发现 Critical/High/Medium 功能缺陷；指出两处 Low 测试盲区（滚动窗口偏移点击、日志返回恢复路径），均已补成可失败的回归用例并复核通过。
- `CGO_ENABLED=0` 的 `linux/amd64` 与 `linux/arm64` 构建通过，`file` 均报告 `statically linked`。
- 构建并覆盖安装 `dist/with-linux_0.6.0_arm64.deb`：deb SHA-256 为 `47ce9b5584c8cec6a4412bafe73c3b8575d10e0f4b83a60aa4cec1131a02c95e`，`/usr/bin/wl` 与 `dist/pkg/wl-linux-arm64` 同为 `0c6941c29aa71f66419d4c5342cdc1ae2b4ac2937363bf6fd7dd5d19b171bb4f`；`dpkg-query` → `0.6.0 arm64 install ok installed`，`wl --version` → `wl 0.6.0`，`dpkg -V with-linux` 无差异。
- 120×40 隔离 tmux socket ＋ 临时 `XDG_CONFIG_HOME` 对已安装 `/usr/bin/wl` 冒烟：主页、帮助、设置、Caddy 与 Docker 弹窗均可打开，各弹窗 `Esc` 可关闭，`q` 正常退出；未触碰真实配置。
- 本机 `/var/run/docker.sock` 当前没有可达的 Docker 守护进程，真实 TTY 下 Docker 弹窗显示不可达态，无法实拍容器列表与日志；列表选择、滚动映射、误操作保护与日志 ID 绑定由假 Unix socket 单测在沙箱外完整覆盖。
- 本次未 commit、未 push、未打 tag，未修改版本号。

## 2026-12-16 · Docker/Caddy 首屏加载优化

### 实现

- 原因：`monitor.Init()` 原先用 2 秒和 5 秒的 `tea.Tick` 启动 Docker/Caddy 轮询，首轮请求必须等完整周期后才发出，主页面会长时间停在「正在加载…」；Caddy 快照还串行请求 `/config/` 与 `/reverse_proxy/upstreams`。
- `monitor.Init()` 改为启动后立即发送 Docker/Caddy 首轮 tick，进入现有 `Update` 状态机；后续仍由 2 秒/5 秒轮询续期，同一时刻最多一个请求，隐藏面板继续暂停采集。
- `caddy.Client.Snapshot` 并行读取配置与上游状态，并用可取消 ctx 在配置接口失败时取消上游请求；配置失败仍返回 `Reachable=false`、`Err` 且不设置 `UpstreamsErr`，配置成功但上游失败仍保留 `Reachable=true` 与 `UpstreamsErr`。

### 验证

- `gofmt -l .` 无输出；`go mod tidy -diff` 无差异；`go vet ./...` 与 `git diff --check` 通过。
- `go test -count=1 ./...` 与 `go test -shuffle=on -count=1 ./...` 全部通过；新增回归覆盖启动后立即调度 Docker/Caddy 首轮 tick、隐藏服务面板收到 tick 不发起请求、Caddy 配置与上游请求并行发起。
- `CGO_ENABLED=0` 的 `linux/amd64` 与 `linux/arm64` 构建通过，`file` 均报告 `statically linked`。
- 构建并覆盖安装 `dist/with-linux_0.6.0_arm64.deb`：deb SHA-256 为 `40ea594209693be6fd3d04139f264cac98b3c5a55e679195727cd555cc7100a7`，`/usr/bin/wl` 与 `dist/pkg/wl-linux-arm64` 同为 `a2678c206242acd9f39db9dc76f4b7031d8c305f6765dd1f1063d8a2f893e4f9`；`dpkg-query` → `0.6.0 arm64 install ok installed`，`wl --version` → `wl 0.6.0`，`dpkg -V with-linux` 无差异。
- 120×40 隔离 tmux socket ＋ 临时 `XDG_CONFIG_HOME` 真实 TTY：本机 Docker/Caddy 可达时，主页面两次测量分别在 164ms、215ms 内完成两张服务卡加载（旧逻辑的 Caddy 首轮请求不会早于 5 秒）；CPU/内存/网络/磁盘/Docker/Caddy 均已渲染，Docker/Caddy/设置/帮助弹窗可打开并由 `Esc` 关闭，`q` 正常退出。
- 本次未操作任何容器，也未读取或输出真实配置；未 commit、未 push、未打 tag，未修改版本号。

## 2026-12-16 · v0.6.1 正式发布

- 版本按语义化版本从 `0.6.0` 升至 `0.6.1`；`VERSION`、`CHANGELOG.md`、`web/version.txt` 与 `web/index.html` 同步。
- 合并远端文档归档与 GitHub Actions 升级后，发布提交链推送至 `e4d709e`（`merge: 合并远端文档与 CI 更新`）；main CI [49810459675](https://github.com/Lifeni/with-linux/actions/runs/49810459675) 成功。
- 推送 annotated tag `v0.6.1`；Release workflow [49810781451](https://github.com/Lifeni/with-linux/actions/runs/49810781451) 成功；Release：https://github.com/Lifeni/with-linux/releases/tag/v0.6.1（`draft=false`、`prerelease=false`）。
- 产物：amd64/arm64 的 tar.gz、deb、rpm 与 `checksums.txt` 共 7 个；全部下载并通过 `sha256sum -c checksums.txt`。官方 `with-linux_0.6.1_arm64.deb` 的 SHA-256 为 `23aa97972bf2ee9e5110cd44a55145a5d63c796f626977a1d7537654bca88ed4`，与 checksum 一致。
- 用官方发布产物覆盖安装：`dpkg-query` → `0.6.1 arm64 install ok installed`，`wl --version` → `wl 0.6.1`，`dpkg -V with-linux` 无差异；`/usr/bin/wl` SHA-256 为 `56f55b378d38c42ead9dad59f1d09dae175f719785b7f35b48d045dcfc2596ff`。
- 120×40 隔离 tmux socket ＋ 临时 `XDG_CONFIG_HOME` 对已安装官方 `/usr/bin/wl` 冒烟：主页正常渲染，Docker/Caddy 在 122ms 内离开加载态；帮助、设置、Docker 与 Caddy 弹窗均可打开并由 `Esc` 关闭，`q` 正常退出；未触碰真实配置。
- 本机未运行 `go test -race`（受 39 位用户地址空间限制），由 main CI 的 amd64 runner 覆盖并通过。
