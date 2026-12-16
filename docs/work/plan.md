# plan.md — with-linux 实施计划

> 产品章程见 [`../product/charter.md`](../product/charter.md)，工作流见 [`../../AGENTS.md`](../../AGENTS.md)。
> 截至 v0.6.0（M0–M49）的完整计划已归档到 [`../archive/plan.md`](../archive/plan.md)；本文件保留 M50 起的现行计划。
> 调研结论见 [`findings.md`](findings.md)，进度与验证记录见 [`progress.md`](progress.md)，已知限制见 [`known-issues.md`](known-issues.md)。
>
> 历史正文中的 `PLAN.md` / `PROGRESS.md` 对应 `../archive/` 下的归档记录，`FINDINGS.md` 对应当前 `findings.md`。

## M50 · 代码审查可靠性与文档结构整改（2026-12-12，用户授权，已完成并验证）

> 用户要求先只读检查项目状态与可改进项，并确认「那你的建议做吧」；随后授权按新增工作区规则整改文档：「可以改动文档内容了，就按咱们新的加的规则来。」

- **范围**：只处理可靠性、性能、可维护性和文档组织，不新增功能、不改版本号、不 commit/push/tag。
- **AI 用量**：Command Code 三个计费请求并行，whoami 与计费查询共享 20 秒单轮预算；两个提供商共用 `internal/provider` 的错误文案、倒计时和快照状态，现有 API 与页面行为保持不变。
- **系统与服务**：Caddy 域名按稳定顺序输出；Docker 日志改为有界环尾读取，只解码完整帧/行并优先保留完整行，单行超限时保留末尾；磁盘统计补充 `hd*`/`xvd*`/`md*`/`nbd*`，挂载识别补充 `zfs`/`bcachefs`/`ntfs3`/`fuseblk`/`udf`/`iso9660`。
- **渲染与结构**：应用每帧只生成一次面板内容；Docker/Caddy 弹窗与监控服务视图拆为独立文件，降低 `app.go` / `view.go` 体积。
- **文档**：完整章程迁入 `docs/product/charter.md`；根 `AGENTS.md` 压缩为项目卡、关键不变量、工作流、常用命令和索引；新增 `docs/development/workflow.md`；工作计划/调研/进度改为 `docs/work/*.md` 小写短横线；新增 `SECURITY.md`；所有现行相对链接和代码注释同步。

### M50 完成定义

- 单测、乱序测试、fuzz、`go vet`、`gofmt`、`go mod tidy -diff`、`git diff --check` 通过；amd64/arm64 静态构建通过。
- ARM64 安装包覆盖安装后 `wl --version` 正常，真实 TTY 覆盖主页、帮助、设置、Docker、Docker 日志、Caddy、Caddyfile 只读视图与退出。
- `docs/README.md` 可到达全部现行文档；`docs/` 普通文件名均为小写短横线；相对链接检查通过；`AGENTS.md` 在 24 KB 目标内。
- 不提交、不推送、不打 tag；不改版本号。

## 纪律

一次只改一件事；改坏即回滚上个可用版本；同一问题修 3 次不好就停下质疑设计；范围扩张先标注再问用户；只读调研先行，破坏性操作先问。
