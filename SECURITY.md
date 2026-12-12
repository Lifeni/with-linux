# 安全说明

## 报告方式

不要通过公开 Issue、截图或日志披露 API Key、主机名、完整 Caddyfile、容器日志或可利用细节。请使用 GitHub 仓库的私密漏洞报告入口；入口不可用时，只提交不含敏感信息的联系请求。

## 数据与权限边界

- 配置保存在 `$XDG_CONFIG_HOME/with-linux/config.json`，其中 API Key 为明文；目标权限为目录 `0700`、文件 `0600`，配置备份也可能包含 Key。
- 联网仅限用户启用的 OpenCode Go / Command Code 用量接口；程序没有遥测，也不会上传 Docker 列表、日志或 Caddyfile。
- Docker socket 等价高权限能力。程序只提供章程列出的状态、日志和启停重启操作，不提供 exec、删除容器、镜像或 Compose 管理。
- Caddy 热重载使用固定命令与配置路径；Caddyfile 只在用户显式打开时读入内存，不编辑、不写回。
- 日志、错误提示和 About 信息不得显示完整 Key；示例统一使用明显假值。
