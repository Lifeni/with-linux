# AGENTS.md — with-linux

> 项目级指令。进入仓库先读本文件、[README](README.md) 与 [文档索引](docs/README.md)。
> 完整的、已经用户逐节确认的产品章程、验收标准、界面规格和数据边界在
> [docs/product/charter.md](docs/product/charter.md)；改动章程类事实前必须先获得用户确认。

## 项目卡

| 项目 | 内容 |
| --- | --- |
| 产品定位 | `with-linux`：面向 Linux 的轻量 TUI 控制面板，命令名 `wl`。主页面只读展示系统状态、Docker/Caddy 状态与用量；设置、Docker、Caddy、帮助均为居中弹窗。 |
| 支持平台 | 仅 `linux/amd64`、`linux/arm64`；不承诺 macOS、Windows、32 位 x86。 |
| 许可证与可见性 | MIT；公开 GitHub 仓库，代码、CI、Release 与仓库元数据均按公开产品处理。 |
| 发布通道与版本 | GitHub Releases（GoReleaser）；应用版本 `vX.Y.Z`，由 `v*` tag 触发发布，正式版本以 Git tag 与 `CHANGELOG.md` 为准。开发期根目录 `VERSION` 保持最近发布版本，不随小改动递增。发布资产含 amd64/arm64 的 `.tar.gz`、`.deb`、`.rpm` 与 `checksums.txt`。 |
| 数据与联网边界 | 配置只写 `$XDG_CONFIG_HOME/with-linux/config.json`（默认 `~/.config/with-linux/config.json`）；本机只读 `/proc`、`/sys`、Docker socket、Caddy 管理 API 与 Caddyfile；联网仅用于用户配置 Key 后的 AI 用量查询；无遥测、无远程管理、无第三方工具加载。 |
| 文档入口 | [docs/README.md](docs/README.md) 是唯一现行文档索引；产品事实源是本文件与 [docs/product/charter.md](docs/product/charter.md)，现行计划/调研/进度/限制在 `docs/work/`，截至 v0.6.0 的历史记录在 `docs/archive/`，安全边界与漏洞报告见 [SECURITY.md](SECURITY.md)。 |
| 最低验证 | `gofmt -l .`、`go mod tidy -diff`、`go vet ./...`、`go test -count=1 ./...`、`go test -shuffle=on -count=1 ./...`；CI 追加 race 与双架构构建；可见 UI 或安装包改动追加真实 TTY 冒烟。完整命令见 [开发验证流程](docs/development/workflow.md)。 |
| 分支与发布 | 默认分支 `main`；功能改动使用短生命周期分支；PR/push 跑 CI，推送 `v*` tag 才发布。未经用户明确授权，不 commit、不 push、不 tag、不发布、不 force push、不改写历史。 |

## 关键不变量

- **只做本机**：不做多机/远程管理，不做插件系统或远程加载第三方代码。
- **主页面只读**：写操作只允许设置弹窗保存 Key/开关、Docker 启停重启、Caddy 热重载；不做容器 exec/删除/镜像/Compose 管理，也不做 Caddy 启停/重启/配置编辑。
- **平台与依赖**：系统监控与 Docker/Caddy 接入保持零新增 SDK 依赖；CI 使用 `CGO_ENABLED=0` 双架构构建。新增依赖前先确认必要性。
- **配置语义**：缺失文件表示未配置；JSON 损坏、读取失败必须分别提示。保存只改目标字段、保留未知字段，目录 `0700`、文件 `0600`；损坏文件修复保存前自动备份 `.bak`/`.bak.N`。旧 `apiKey` 迁移只在检测到该字段时执行。
- **秘密边界**：不读取或回显真实 Key、`.env`、私钥、账号密码、签名材料或生产数据；测试和文档只用明显假值。Docker inspect 只允许读取 `Config.Tty`，日志只在内存保留，Caddyfile 只读且不写回。
- **轮询语义**：系统采样固定 1 秒、历史 120 点；AI 成功后 60 秒刷新、失败后 10 秒重试；Docker 2 秒、Caddy 5 秒；隐藏的 AI/Docker/Caddy 自动轮询暂停，对应弹窗打开时立即刷新并保持需求轮询。
- **界面事实**：标题栏 + 系统状态网格，无 tab 栏、无底部快捷键栏；鼠标可用，同时保留不显示提示的静默键盘操作。完整布局、配色、交互和弹窗规格只以 [产品章程](docs/product/charter.md) 为准。
- **文档大小**：本文件目标不超过 24 KB，硬上限 32 KB；超限时把细节移入 `docs/product/`、`docs/agents/` 或既有专题文档，本文件只保留项目卡、常用命令、关键不变量和索引。

## 工作流

1. **先只读调研**：读本文件、README、`docs/README.md` 和相关子目录说明；列出目录、读代码、跑只读命令。破坏性操作、覆盖用户文件、重写历史前必须先确认。
2. **范围扩张先说清楚**：提案必须标注「这是范围扩张，需要用户确认」，先更新产品章程再实现；非目标清单里的东西永不做。一次只改一件事；同一问题修 3 次仍不对就停下来质疑设计。
3. **验证后再声称完成**：按改动风险运行格式、模块一致性、vet、单测、乱序测试、race/双架构构建；涉及可见 UI 时用隔离配置启动真实 TTY，不抢占用户当前鼠标/键盘焦点。测试需要监听回环端口或 Unix socket 时，在沙箱外执行并说明原因。
4. **改完默认安装**：代码改动通过验证后，默认构建 ARM64 包并覆盖安装，再对已安装的 `/usr/bin/wl` 复验；除非用户明确说这次不装。安装与打包命令见 [开发验证流程](docs/development/workflow.md)。
5. **文档跟随事实**：行为、命令、路径或验收标准变化时，同步更新对应现行文档与索引；调研与限制分别维护在 `docs/work/findings.md` 和 `docs/work/known-issues.md`；已完成的计划与逐里程碑验证记录归档到 `docs/archive/`，保留真实结果，不粉饰失败。
6. **提交与敏感信息**：提交前检查 `git status`/`git diff` 是否混入无关改动，并扫描真实 Key 片段、家目录、用户名、主机名、私网地址与业务数据。只提交用户确认的当前仓库改动；不同主题分开提交。
7. **不碰其他仓库与用户改动**：单一任务只改目标仓库；发现无关未提交改动时只报告，不覆盖、不回滚、不清理。`with-linux` 的唯一可编辑源码以本机 `/home/you/code/with-linux` 为准。

## 常用命令

```bash
gofmt -l .
go mod tidy -diff
go vet ./...
go test -count=1 ./...
go test -shuffle=on -count=1 ./...

GOCACHE=/tmp/with-linux-go-cache GOTMPDIR=/tmp \
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o /tmp/wl-arm64 ./cmd/wl

GOCACHE=/tmp/with-linux-go-cache GOTMPDIR=/tmp bash scripts/mkdeb.sh "$(dpkg --print-architecture)"
sudo dpkg -i "dist/with-linux_$(cat VERSION)_$(dpkg --print-architecture).deb"
/usr/bin/wl --version
```

`go test -race` 由 CI 的 amd64 runner 执行；本机若受地址空间限制无法运行，记录原因，不修改测试参数。可见 UI 冒烟优先使用临时 `XDG_CONFIG_HOME` 和独立 tmux 会话，避免读取真实配置；具体步骤见 [开发验证流程](docs/development/workflow.md)。

## 文档地图

- [产品章程与验收标准](docs/product/charter.md)：定位、非目标、A1–A10、界面布局、弹窗、主题与数据获取约束。
- [开发、验证与发布流程](docs/development/workflow.md)：本地命令、真实 TTY 冒烟、打包安装、CI 与发布口径。
- [实施计划](docs/work/plan.md)：M50 起的里程碑、范围扩张记录和完成定义。
- [调研结论](docs/work/findings.md)：端点、字段、环境实测和踩坑。
- [进度与验证记录](docs/work/progress.md)：M50 起的实现、验证输出、回归与发布过程。
- [已知问题与未实测项](docs/work/known-issues.md)：仍影响当前版本判断的限制。
- [历史计划与验证记录](docs/archive/README.md)：截至 v0.6.0（M0–M49）的完整计划与逐里程碑记录。
- [安全说明](SECURITY.md)：数据边界、Key 存储与权限、联网域名、Docker/Caddy 权限和私密漏洞报告。
- [介绍页维护](web/README.md)：静态介绍页、点阵资源、字体与版本号。
- [CHANGELOG](CHANGELOG.md)：对外版本变化；README 只做展示页，不承载完整手册。

## 章程变更

产品定位、非目标、验收标准、默认布局、数据源、写操作范围、品牌或许可证发生变化时：

1. 先向用户说明这是范围扩张或品牌/发布决策，需要确认。
2. 确认后先更新 [产品章程](docs/product/charter.md) 和相关索引，再改代码。
3. 不因为工程整理而擅自改名、换品牌、修改许可证或扩大公开范围。
