# 本机会话导出器开发指南

组员从 fork 根目录运行以下命令即可确认手上的代码。课程功能从
AgentsView `v0.48.0` 分出，开发分支为 `feat/local-harness-capture`。

```sh
git status --short --branch
git log --oneline v0.48.0..HEAD
```

首次接手时，可以先用仓库自带的 Pi 会话走一遍发现、导出、回查和浏览。
组员使用的命令与配置示例见 [README 操作手册](../README.md)。

## 按改动选择入口

| 想改什么 | 从哪里开始 | 改完检查什么 |
| --- | --- | --- |
| 自动发现、目录配置、文件匹配 | [CLI 配置入口](../cmd/agentsview/evidence.go) 的 `selectionFlags.sources`；[发现与读取](../internal/evidence/files.go) 的 `Discover` | 默认根目录和等价的 `--root` 应得到同一 Key；缺失的根目录跳过，可定位的读取失败进入诊断。 |
| Hermes 或 OpenCode 数据库格式 | [数据库读取](../internal/evidence/database.go) 的 `databaseSnapshot` | 用含两个会话的活跃 WAL 数据库检查。未知列及其 SQLite 类型应保留，另一会话的行应排除。 |
| 消息、工具调用、patch 或新事件类型 | [类型定义](../internal/evidence/model.go) 和 [原生事件映射](../internal/evidence/events.go) | 同时检查载荷类型、`kind`、反序列化和源记录引用。保留未知事件；工具输入、工具返回和文件变更分别建模。 |
| 文件保全、幂等或浏览 | [快照存储](../internal/evidence/store.go)、[原始记录页面](../internal/evidence/view.go)、[浏览服务](../cmd/agentsview/evidence.go) 的 `serveCaptures` | 重复导出应复用快照，内容变化后旧快照仍可读。原生文件按字节比对；网页事件能回查到对应的原始行。 |

新增一种来源时，先找一份带格式版本的脱敏样例。查看上游
`internal/parser` 已有的解析器和目录配置，再接入发现与采集。
样例至少应说明会话身份来自哪个字段、一个文件是否含多个会话，以及如何区分工具请求和执行结果。
例如，只有编辑请求时保留“结果未知”；若日志只提供工作区 diff，则保留来源实际记录的变更阶段。

## 本地验证与交接

在仓库根目录执行。首次编译时，使用与
[跨平台 CI](../.github/workflows/harness-capture.yml) 相同的 CGO、SQLite 头文件和价格快照设置。

```sh
go test -tags fts5 ./internal/evidence
go test -tags fts5 ./cmd/agentsview -run '^TestSelectedCaptureWorkflow$'
```

第一条验证原生格式、会话隔离和快照，第二条从 CLI 入口一路验证到回环 HTTP 接口。
外部样例测试 `TestExternalCorpora` 需要 `HARNESS_TEST_CORPORA`，未设置时会跳过。
固定版本和样例目录布局见[验证范围](../docs/harness-capture.md#验证范围)。

使用临时来源和独立的 `--data-dir` 写回归测试。报告兼容性时，分别记录操作系统、
harness 版本、样例导出结果和真机默认目录发现结果。只有合成样例时，将真机覆盖留为待验证。
每完成一个可独立验证的功能或修复就提交一次，相关回归测试随改动提交；
提交说明写清用户能观察到的变化，下一位组员即可从 Git 历史定位。
