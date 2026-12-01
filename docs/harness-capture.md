# 本机会话导出

本 fork 基于 AgentsView v0.48.0（提交 `14ab8dd347ec341f15ba0cf8ae519ee198d61557`），沿用仓库中的 MIT 许可。课程功能只读取本机已有的会话。原生输入可以正在写入，组员无需安装全部六种 harness。

## 发现、选择和浏览

从 [README 的 TL;DR](../README.md#tldr导出一条会话) 进入 Release 下载对应平台包。在平台包的解压目录运行以下 PowerShell 命令。Linux、macOS 和 WSL 将程序名换成 `./agentsview`。

```powershell
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$av = '.\bin\agentsview.exe'
& $av discover
& $av capture <选中的Key>
& $av capture list
& $av capture serve
```

将 `<选中的Key>` 替换为 `discover` 输出中的完整 `Key`。可一次指定多个。每个成功的会话输出一个快照 ID。打开服务打印的本机地址即可浏览，按 Ctrl+C 关闭。列表支持按 harness、项目、来源和正文搜索。事件详情可打开原始行，或下载所选会话原件。点击「AgentsView 搜索与浏览」可进入上游会话界面。

```powershell
& $av capture list --harness codex --query "apply_patch"
& $av capture list --session <选中的Key>
& $av capture show <快照ID>
& $av capture show <快照ID> --record 2
```

`--record` 和 `--artifact` 使用从 0 开始的索引。网页的下载链接与 `capture show <快照ID> --artifact 0` 返回相同的字节。共享数据库的原始行在快照的 `Records` 中。完整载荷可能含有本地路径、提示词和工具参数，导出保留这些原文。浏览服务绑定 `127.0.0.1`，只开放读取接口。

## 搜索位置与输出位置

默认使用 AgentsView 为各系统解析的目录和环境变量。通过 `--data-dir` 指定一个独立数据目录，或设置 `AGENTSVIEW_DATA_DIR`。原始快照保存在该目录的 `evidence/captures.sqlite`。同一来源内容重复导出会得到同一快照 ID。网页用所选快照生成上游搜索索引，源文件移走后仍可回查。列表按原生活动排序，回退到文件修改时间时在会话的 `TimeSource` 中标记为 `file`。

在数据目录的 `config.toml` 中，可沿用上游的目录与禁用选项，也可为证据导出按运行系统配置根目录。系统键为 `windows`、`linux`、`darwin`。WSL 使用 `linux`。以下配置仅作示例：

```toml
disabled_agents = ["deepseek-harness"]
pi_dirs = ["/home/team/.pi/agent/sessions"]

[evidence.roots.windows]
codex = ['D:\AgentData\codex\sessions', 'D:\AgentData\codex\archived_sessions']

[evidence.patterns]
opencode = ["opencode.db", "opencode-*.db"]
```

导出器使用的 harness 名为 `codex`、`pi`、`hermes`、`opencode`、`dsh`、`antigravity`。上游的 `disabled_agents` 沿用上游名称，其中 dsh 对应 `deepseek-harness`，Antigravity 的独立 CLI 对应 `antigravity-cli`。

显式传入 `--root harness=目录` 会将本次发现或采集限定在给出的根目录，可重复使用。发现和采集时使用相同的根目录。匹配模式对文件名生效，查找会递归进入子目录。缺失目录自动跳过，已找到但无法读取的来源出现在 `Diagnostics`。

## 原始记录与类型

- JSONL 快照保留文件原件、物理行号和原文。一个文件含多个可识别的会话头时，仅保留选中会话的行。`selected-lines` 标记这种来源。`Record.Line` 始终指向原文件中的行号。Zstandard 文件的行号指向解压后的内容。
- 数据库通过一致的只读事务读取选中会话的记录，保留列名、SQLite 存储类型及未知列。BLOB 用 `$sqlite_blob` 下的 Base64 表示。文件名、表和行键都能回查。
- 各种事件共享会话、顺序、原生类型、时间和源记录引用，载荷使用独立 Go 类型。补丁正文可能是消息内容、工具输入或来源报告的变更。执行状态来自来源；仅有请求时保留「结果未知」。Pi 的 `Node` 与 `Parent` 保留分支关系。
- dsh 的明文及 Zstandard 多代原件均保留，默认展示最高可读完整代际。Antigravity 同目录两种 transcript 均保留，优先展示可读完整版。只有私有存档时列出诊断。损坏行或不可用代际在快照中标明位置。

## 直接读取 SQLite

成功运行一次 `capture` 后，可用带 JSON 函数的 SQLite 客户端只读打开导出库。使用 `--data-dir` 或 `AGENTSVIEW_DATA_DIR` 时，把下面的 `$HOME/.agentsview` 换成采集时的数据目录。以下命令适用于 PowerShell、macOS、Linux 和 WSL，需要本机已有 `sqlite3` 命令。

```sh
sqlite3 -readonly "$HOME/.agentsview/evidence/captures.sqlite"
```

| 位置 | 含义 |
| --- | --- |
| `snapshot` | 每行是一个快照。`hash` 是 `capture show` 接受的快照 ID，`session` 是发现时的会话 Key，`native_id` 是 harness 自己的 ID。`activity` 是 Unix 毫秒，`partial = 1` 时可查看清单中的 `Diagnostics`。 |
| `snapshot.manifest` | UTF-8 JSON，以 BLOB 存储。SQL 中先转成 TEXT，再按大小写读取 `Version`、`Session`、`Events`、`Records`、`Artifacts` 等字段。下面的查询适用于清单版本 1。 |
| `blob` | `hash` 是文件内容的 SHA-256，对应 `Artifacts[].Hash`，`bytes` 保存实际字节。数据库来源的原始行保存在清单的 `Records` 中。 |

**列出每个会话最近一次导出的快照**，按会话活动时间排序。复制目标行的 `snapshot_id` 供下面两条查询使用。

```sql
WITH latest AS (SELECT MAX(seq) AS seq FROM snapshot GROUP BY session)
SELECT s.hash AS snapshot_id, s.session AS session_key, s.harness, s.title,
       datetime(s.activity / 1000.0, 'unixepoch') AS activity_utc, s.partial
FROM snapshot AS s JOIN latest USING (seq)
ORDER BY s.activity DESC, s.seq DESC;
```

在 sqlite3 提示符中设置参数，将占位符替换为完整 ID。用程序执行 SQL 时，可直接绑定同名字符串参数。

```text
.parameter init
.parameter set :snapshot '替换为快照ID'
```

**从事件回查原始记录**。`Kind` 决定 `Payload` 的结构。`Record` 是当前快照内 `Records` 数组的下标，从 0 开始。有重复表示时，`AlsoRecorded` 给出其他原始记录的下标。文件记录的 `Line` 从 1 开始，数据库记录可读 `Table`、`Key`、`Fields` 和 `StorageClasses`。

```sql
SELECT json_extract(e.value, '$.Order') AS event_order,
       json_extract(e.value, '$.Kind') AS kind,
       json_extract(e.value, '$.Payload') AS payload,
       json_extract(e.value, '$.Record') AS record_index,
       json_extract(CAST(s.manifest AS TEXT),
                    '$.Records[' || json_extract(e.value, '$.Record') || ']') AS native_record
FROM snapshot AS s, json_each(CAST(s.manifest AS TEXT), '$.Events') AS e
WHERE s.hash = :snapshot AND e.type = 'object'
ORDER BY event_order;
```

**核对文件来源与字节数**。`original` 表示完整原件，`selected-lines` 表示共享文件中选中会话的行。程序需要原始字节时，可把 `length(b.bytes)` 换成 `b.bytes`，作为二进制数据读取。

```sql
SELECT json_extract(a.value, '$.Path') AS source_path,
       json_extract(a.value, '$.Format') AS format,
       b.hash AS sha256, length(b.bytes) AS byte_count
FROM snapshot AS s
JOIN json_each(CAST(s.manifest AS TEXT), '$.Artifacts') AS a
JOIN blob AS b ON b.hash = json_extract(a.value, '$.Hash')
WHERE s.hash = :snapshot;
```

## 验证范围

| Harness | 样例导出 | 原始记录回查 | 组员真机自动发现 |
| --- | --- | --- | --- |
| Codex | 已验证，含重复表示及共享文件 | 文件字节、行号、未知字段 | 待验证 |
| OpenCode | 已验证，含 SQLite V1/V2 重叠与活跃 WAL | 选中会话的原始行、旧表示及隔离边界 | 待验证 |
| Hermes | 已验证，含共享数据库与活跃 WAL | 原始列、BLOB、父会话、来源 | 待验证 |
| Pi | 已验证，含分支 | 各分支条目与父节点 | 待验证 |
| dsh | 已验证 v0–v4 文件选择和 Zstandard 解码 | 原始代际与损坏尾行 | 待验证 |
| Antigravity | 已验证 transcript、完整版及私有存档诊断 | 步骤、工具返回及原始行 | 待验证 |

运行 `go test -tags fts5 ./internal/evidence` 验证来源与保全，运行 `go test -tags fts5 ./cmd/agentsview -run TestSelectedCaptureWorkflow` 验证 CLI、网页和会话 API。Go 构建所需的嵌入资源可先用 `make pricing-snapshot frontend` 准备。上游项目的 `make test` 同样适用。

外部交叉验证使用 [agentminutes v0.9.0](https://github.com/agent-ecosystem/agentminutes/tree/v0.9.0) 和 [Agent Sessions v7.0.1](https://github.com/jazzyalex/agent-sessions/tree/v7.0.1) 的公开样例。将两个 checkout 分别命名为 `agentminutes`、`bench`，把父目录放入环境变量 `HARNESS_TEST_CORPORA` 即可启用 `TestExternalCorpora`。测试比较 Codex 和 Antigravity 的工具调用、结果数量，并检查 Agent Sessions 多会话样例的分流和逐字节还原。
