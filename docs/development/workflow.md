# 开发、验证与发布流程

> 本文是可复现的开发入口。产品事实与验收标准见 [`../product/charter.md`](../product/charter.md)，
> 项目卡和工作流约束见 [`../../AGENTS.md`](../../AGENTS.md)，现行文档总索引见 [`../README.md`](../README.md)。

## 1. 源码与环境

- 唯一可编辑源码以本机 `/home/you/code/with-linux` 为准；Windows 只作为远程编辑和终端入口。
- Go 版本以 `go.mod` 为准；目标平台只有 `linux/amd64` 与 `linux/arm64`。
- 配置路径为 `$XDG_CONFIG_HOME/with-linux/config.json`（默认 `~/.config/with-linux/config.json`）。开发验证优先使用临时 `XDG_CONFIG_HOME`，不要读取或回显真实配置。
- 开发期根目录 `VERSION` 保持最近发布版本；正式版本以 Git tag 与 `CHANGELOG.md` 为准。只有用户明确宣布发版时才提升版本号。

如果默认 Go 构建缓存不可写，先设置：

```bash
export GOCACHE=/tmp/with-linux-go-cache
export GOTMPDIR=/tmp
```

## 2. 基础验证

每次代码改动至少运行：

```bash
gofmt -l .
go mod tidy -diff
go vet ./...
go test -count=1 ./...
```

有测试顺序、共享状态或并发改动时追加：

```bash
go test -shuffle=on -count=1 ./...
```

涉及回环端口或 Unix socket 的测试在受限沙箱里可能因 `operation not permitted` 失败；这不是产品失败，需在允许监听本地端口的真实环境重跑并记录原因。

`go test -race` 由 CI 执行。本机内核若不支持所需的虚拟地址布局，记录限制并以 CI 的 race 结果为准，不要为了绕过环境问题修改测试或运行参数。

## 3. 双架构构建

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o /tmp/wl-linux-arm64 ./cmd/wl
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /tmp/wl-linux-amd64 ./cmd/wl
file /tmp/wl-linux-arm64 /tmp/wl-linux-amd64
```

两个产物都必须是静态 ELF；CI 使用相同口径。

## 4. 真实 TTY 冒烟

可见 UI 改动完成后，用隔离配置和独立 tmux 会话验证，不抢占用户当前鼠标、键盘或焦点：

```bash
CFG=$(mktemp -d /tmp/wl-smoke-XXXXXX)
SESSION=wl-smoke-$$
tmux new-session -d -s "$SESSION" -x 120 -y 40 \
  "env XDG_CONFIG_HOME=$CFG /usr/bin/wl"
sleep 2
tmux capture-pane -p -t "$SESSION" -S -40
```

最低覆盖：

- 主页面能渲染 CPU、内存、网络、磁盘、Docker、Caddy 面板；
- `?`、`s`、`d`、`c` 能打开帮助/设置/Docker/Caddy 弹窗，`Esc` 能关闭；
- Docker 列表能进入日志视图，Caddy 能进入只读配置文件视图；
- `q` 能退出，tmux 会话结束。

需要发送鼠标事件时，优先向隔离 tmux 会话发送 SGR 序列，不要操纵真实指针。日志与截图不得包含真实 Key、主机名、私网地址或业务数据。

## 5. 构建安装包

默认读取根目录 `VERSION` 和当前架构：

```bash
GOCACHE=/tmp/with-linux-go-cache GOTMPDIR=/tmp \
  bash scripts/mkdeb.sh "$(dpkg --print-architecture)"
ls -lh dist/with-linux_"$(cat VERSION)"_"$(dpkg --print-architecture)".deb
sha256sum dist/with-linux_"$(cat VERSION)"_"$(dpkg --print-architecture)".deb
```

安装并验证已安装二进制：

```bash
sudo dpkg -i "dist/with-linux_$(cat VERSION)_$(dpkg --print-architecture).deb"
dpkg-query -W -f='${Package} ${Version} ${Architecture} ${Status}\n' with-linux
/usr/bin/wl --version
```

如果本机装有更高版本的临时开发包，按项目章程加 `--force-downgrade`。默认每次代码改动通过验证后都重新构建并覆盖安装；用户明确说本次不装时才跳过。

## 6. CI 与发布

- CI 覆盖格式、`go mod tidy` 一致性、vet、单测、race 和双架构构建。
- 发布由 `v*` tag 触发 GoReleaser，生成 GitHub Release 资产。
- tag、push、Release、force push 和历史改写都必须获得用户明确授权。
- 正式发布前同步版本、`CHANGELOG.md`、Release 标题与产物版本，并校验产物校验和。
- CI、发布规则和版本口径的改动属于需要用户确认的变更，不随普通功能改动顺带提交。

## 7. 文档维护

- 现行文档统一从 [`../README.md`](../README.md) 进入；新增文档必须从索引可达。
- 根目录约定文件保持全大写；`docs/` 下新普通文档使用小写短横线。
- 现行计划、调研、进度和已知限制分别维护在 `docs/work/plan.md`、`findings.md`、`progress.md`、`known-issues.md`；截至 v0.6.0 的历史计划与逐里程碑记录归档在 `docs/archive/`，历史正文里的 `PLAN.md` / `PROGRESS.md` 指归档文件，`FINDINGS.md` 指 `docs/work/findings.md`。
- `AGENTS.md` 目标不超过 24 KB、硬上限 32 KB；超出时把细节移入 `docs/product/` 或 `docs/agents/`，根文件只保留项目卡、常用命令、关键不变量和索引。
- 文档中的命令、路径和配置必须真实存在；改名后检查全仓引用。

## 8. 提交前检查

```bash
git status --short
git diff --check
git diff
```

确认只包含当前仓库、当前主题的改动，没有混入用户未提交内容或其他仓库文件。测试和文档示例只能使用明显假值。提交信息使用 Conventional Commits；一次提交只做一件事。
