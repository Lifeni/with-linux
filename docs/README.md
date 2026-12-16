# 文档

> 本文件是 `with-linux` 的唯一现行文档索引。项目指令与工作流见 [`../AGENTS.md`](../AGENTS.md)，产品事实以该文件与产品章程为准。

## 产品与流程

- [产品章程与验收标准](product/charter.md)：定位、非目标、A1–A10、界面布局、弹窗、主题与数据边界。
- [开发、验证与发布流程](development/workflow.md)：本地命令、真实 TTY 冒烟、打包安装、CI 与发布口径。
- [项目指令与工作流](../AGENTS.md)：项目卡、关键不变量、常用命令和执行边界。

## 工作记录

- [实施计划](work/plan.md)：M50 起的现行里程碑、范围扩张记录和完成定义。
- [调研结论](work/findings.md)：端点、字段、环境实测和踩坑。
- [进度与验证记录](work/progress.md)：M50 起的实现、验证输出和发布过程。
- [已知问题与未实测项](work/known-issues.md)：当前仍需关注的限制。

## 历史归档

- [历史计划与验证记录](archive/README.md)：截至 v0.6.0（M0–M49）的完整计划与逐里程碑记录，用于追溯。

历史正文中的 `PLAN.md` / `PROGRESS.md` 对应 `archive/` 下的归档文件，`FINDINGS.md` 对应当前 `work/findings.md`。

## 安全与版本

- [安全说明与漏洞报告](../SECURITY.md)：配置与 Key、系统/Docker/Caddy 权限、联网域名、支持版本和私密报告方式。
- [版本更新](../CHANGELOG.md)
- [介绍页维护](../web/README.md)
