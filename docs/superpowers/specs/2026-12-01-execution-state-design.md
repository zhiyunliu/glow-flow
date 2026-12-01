# 执行状态持久化设计（阶段一）

> 状态：已实施(glow-flow 9b9e7ec、a773ec6、0af14dc、61ea640；glow-flow-manager dc41d37)
>
> 涉及范围：glow-flow 引擎与运行时、三种状态存储(memory/redis/xdb)、examples/flowapp、glow-flow-manager 执行历史

## 1. 背景

引擎可以配置 `StateStorage`，但执行过程中从未写入：[engine.go](../../../engine.go) 只保存了存储对象，仓库中除存储实现自身外没有任何地方读写实例或节点状态。节点的执行情况只保存在内存中的执行作用域([runtime.go](../../../runtime.go))，流程结束或进程退出后即丢失。

glow-flow-manager 的执行历史页面读取 `flow_instance_state` / `flow_node_state` 两张表，目前始终为空。

## 2. 目标与范围

目标：

- 每个流程实例在开始、结束时写入实例状态。
- 每一次节点执行(包括循环体、节点组、汇聚节点)在开始、结束时写入执行记录：状态、输入、输出、走向的关系、错误、起止时间。
- 进程异常退出后，可从存储中看到实例停在哪些节点(状态为 running 的执行记录)。
- 不修改任何节点的实现。

不在本阶段：

- 断点续跑、节点重试(阶段二)。
- 汇聚节点等待中已到达的消息、循环进度的持久化(阶段二)。
- 超大输入输出的截断、redis 状态的过期清理。

## 3. 需确认的决策

| # | 决策 | 推荐 | 备选 |
|---|---|---|---|
| D1 | 节点状态粒度 | 每次执行一条记录，主键为(实例ID, 执行序号) | 每个节点一条汇总记录(保持现有主键) |
| D2 | 写入方式 | 同步写：节点执行前、执行后各写一次 | 后台异步批量写 |
| D3 | 写入失败 | 默认记录日志并继续执行；可开启严格模式中断执行 | 始终中断 |
| D4 | 记录级别 | 引擎全局设置(默认记录实例和节点)，流程可通过 `metadata.extparams.state_level` 覆盖 | 只有全局设置 |
| D5 | 接口与表结构 | 直接修改(目前没有任何程序写入，表中无数据) | 新增接口并保留旧接口 |
| D6 | 内存存储 | 增加容量上限，超出后淘汰最早结束的实例 | 不处理(开启写入后内存会持续增长) |

D1 的理由：同一节点在一个实例中会执行多次——循环体每轮执行一次；fork 后两条路径汇到同一个非汇聚节点时执行两次。按节点只存一条会互相覆盖，并发时最终保存的还可能是先结束那次的状态；阶段二恢复执行也需要知道每一次执行的输入和状态。代价是存储接口、表结构、manager 都要调整。

D2 的理由：异步写在进程崩溃时会丢失最后一段状态，而这正是排查问题、恢复执行最需要的部分；阶段二也要求"先写 running 再执行"。代价是每次节点执行多两次存储写入的延迟，可用 D4 对高频流程降级。

## 4. 状态模型

### 4.1 实例状态 InstanceState

保留现有字段，新增：

| 字段 | 说明 |
|---|---|
| `input` | 流程输入数据 |
| `executor` | 执行进程标识 `hostname:pid`，用于排查长期停留在 running 的实例；阶段二用作租约持有者 |

写入内容：

- 开始：`status=running`、`created_at`、`updated_at`、`input`、`executor`
- 结束：`status`、`error`、`updated_at`、`finished_at`

结束状态判定(依据流程执行返回的首个节点错误)：

| 情况 | status |
|---|---|
| 没有节点错误 | `completed` |
| 错误为 `context.Canceled` | `canceled` |
| 其他错误(含超时) | `failed` |

`current_node_ids` 不在执行过程中维护(并发分支频繁更新同一行会形成热点)，执行中的节点由状态为 running 的执行记录得出。`variables` 保留，本阶段不写入。

### 4.2 节点执行记录 NodeState

一次节点执行一条记录：

| 字段 | 说明 |
|---|---|
| `instance_id`、`chain_id`、`version`、`node_id` | 同现有 |
| `seq` (新增) | 实例内执行序号，从 1 递增；与 `instance_id` 组成主键 |
| `parent_seq` (新增) | 通过 `ExecuteNode` 执行时调用方节点的 `seq`(for/while 循环体、groupaction 节点组)；顶层执行为 0 |
| `call_index` (新增) | 第几次被调用方执行，从 0 开始；在 for/while 中即迭代序号 |
| `from_seqs` (新增) | 前驱执行的 `seq`：普通节点 1 个；汇聚节点为各到达分支；起始节点、循环体首节点为空 |
| `status` | `running` → `completed` / `failed` |
| `relations` (新增) | 走向的关系，如 `["success"]`；inclusive 节点可能有多个 |
| `end` (新增) | 是否结束了所在分支(如 end 节点) |
| `attempts` | 本阶段固定为 1 |
| `input` / `output` | 消息数据快照；汇聚节点的 `input` 为 `[{from_node_id, from_seq, data}]` |
| `error` | 执行错误：节点返回 error、panic、上下文取消或超时 |
| `started_at` / `finished_at` | 起止时间 |

`status` 只表示执行本身是否出错。节点按业务逻辑走 failure 关系时，`status` 仍为 `completed`，`relations` 为 `["failure"]`。

### 4.3 示例

`order_fulfill`(fork → for 循环预占库存 → join)的部分执行记录：

```
seq  node_id          parent_seq  call_index  from_seqs  status     relations
1    f_fork           0                                  completed  success
2    f_reserve        0                       1          completed  success
3    f_reserve_item   2           0                      completed  success    第 1 个商品
4    f_item_ok        2           0           3          completed  true
5    f_reserve_item   2           1                      completed  success    第 2 个商品
6    f_item_ok        2           1           5          completed  true
7    f_join           0                       1,2        completed  success
...
```

`seq` 在节点被提交执行时分配，因此汇聚节点在触发时才获得序号。

## 5. 写入时机

```
Engine.Dispatch
 ├─ 写实例状态 running
 ├─ dispatcher.Dispatch
 │    每次节点执行：
 │      分配 seq → 写 running(input) → Execute / Join → 写 completed / failed(output、relations、error)
 │      → 提交后续节点(后续节点的 from_seqs 为本次 seq)
 └─ 写实例状态 completed / failed / canceled
```

- 写入在节点自己的 goroutine 中进行，不持有作用域锁，不影响其他分支的调度。
- 汇聚节点在触发时记一次执行；消息到达时不写(阶段二补充)。
- `ExecuteNode`：从上下文中取得调用方的执行记录，得到 `parent_seq`，并按调用次数分配 `call_index`；子作用域中的所有执行都带上这两个值。异步执行(for 的 async 模式)同样记录。
- 写入使用 `context.WithoutCancel(ctx)` 并单独设置写入超时(默认 5s)，保证流程超时或被取消后仍能写入最终状态。
- 输入输出在记录时序列化为 JSON 快照，后续节点修改消息数据不影响已记录的内容；无法序列化时记录 `{"_error": "..."}` 占位，不影响执行。

写入失败的处理：

| 写入 | 默认 | 严格模式 |
|---|---|---|
| 实例 running | 记录日志，继续执行 | `Dispatch` 返回错误，不执行流程 |
| 节点 running | 记录日志，继续执行 | 不执行该节点，按节点执行失败结束所在分支 |
| 节点结果 | 记录日志，继续执行 | 所在分支以该错误结束 |
| 实例结束 | 记录日志 | 记录日志(流程已执行完，`Dispatch` 仍返回执行结果) |

## 6. 引擎与运行时改动

新增引擎选项(与现有 `Option` 风格一致，现有调用不受影响)：

```go
glowflow.NewEngine(
	glowflow.WithStateStorage(storage),
	glowflow.WithStateLevel(glowflow.StateLevelNode), // StateLevelNone / StateLevelInstance / StateLevelNode，默认 Node
	glowflow.WithStateStrict(false),                  // 严格模式，默认关闭
	glowflow.WithStateWriteTimeout(5*time.Second),    // 单次写入超时
)
```

- 未配置存储时不记录，运行时没有额外开销。
- 流程级覆盖：`metadata.extparams.state_level` 取值 `none` / `instance` / `node`，加载流程时读取。
- `Dispatch` 出错时也返回实例ID，便于按实例ID查询失败的执行。

内部实现：

- 新增 `state.recorder.go`：实例记录器，持有实例信息、`seq` 计数器、写入策略。由 `Engine.Dispatch` 创建，通过上下文传给运行时。自定义 `Dispatcher` 不受影响(只记录实例状态)。
- [runtime.go](../../../runtime.go)：
  - `spawnLocked` 分配 `seq`、记录 `from_seqs`；goroutine 中依次写 running → 执行 → 写结果 → `complete`。
  - `complete` 提交后续节点时传入本次 `seq`；汇聚状态同时收集到达分支的 `seq`。
  - 节点收到的上下文附带本次执行记录，`ExecuteNode` 据此得到 `parent_seq` / `call_index`。
- 不修改任何节点实现。

## 7. 存储接口与实现

接口变化([state.storage.go](../../../state.storage.go))：

```go
DeleteInstanceState(ctx, instanceID string) error                  // 同时删除该实例的执行记录
SaveNodeState(ctx, state NodeState) error                          // 按 (InstanceID, Seq) 写入
GetNodeState(ctx, instanceID string, seq int64) (NodeState, error) // 原参数为 nodeID
ListNodeStates(ctx, filter NodeStateFilter) ([]NodeState, error)   // 按 instance_id、seq 排序
// 移除 DeleteNodeState(ctx, instanceID, nodeID)
```

memory：

- 键改为(实例ID, seq)。
- 新增 `WithMaxInstances(n)`，默认 1000；超出时淘汰最早结束的实例及其执行记录，运行中的实例不淘汰。`defaults` 包使用默认值。

redis：

- 实例状态不变：`glowflow:state:instance:{id}` + 实例索引集合。
- 执行记录改为每个实例一个 hash：`glowflow:state:nodes:{instanceID}`，field 为 `seq`。原全局节点索引集合(按节点)改为按实例的索引集合 `glowflow:state:node-instances`，移除删除单个节点状态的 lua 脚本。
- 按实例查询为一次 `HGETALL`；不带实例ID的查询需遍历索引中的所有实例，只适合排查使用。
- 删除实例时同时删除对应的 hash 及索引。

xdb：

- `flow_node_state` 新增 `seq bigint`，主键改为 `(instance_id, seq)`，增加索引 `(instance_id, node_id)`。
- 升级脚本：表存在且没有 `seq` 列时，空表直接重建；非空表连同约束重命名为 `flow_node_state_bak`，重建后按 `create_time` 为每个实例的旧记录编号 `seq` 并复制到新表，`flow_node_state_bak` 保留待手动删除。脚本可重复执行。
- 保存语句(MERGE)的匹配条件、查询的排序相应调整。

## 8. glow-flow-manager 执行历史

- `sqls.ListNodeStates`：查询 `seq`，按 `seq` 排序。
- `models`：`DBNodeState`、`NodeStateInfo` 增加 `seq`、`parent_seq`、`call_index`、`from_seqs`、`relations`。
- `History.vue`：
  - 节点执行表格的 `row-key` 改为 `seq`，增加序号、调用方、迭代列；循环体、节点组中的执行按调用方分组显示。
  - 流程图上的节点状态按节点汇总：有 running 为执行中；否则有 failed 为失败；否则为完成。
  - 连线高亮按 `from_seqs` 精确计算(现在是两端节点都成功就高亮)。
  - "当前节点"改为显示状态为 running 的执行记录。
- `docs/sql` 同步 `flow_node_state` 的结构变化。

## 9. 性能影响

- 每次节点执行增加两次同步写入。以本地 SQL Server 单次 MERGE 1~3ms 估算，20 个节点的流程增加约 40~120ms；循环 1000 次、循环体 3 个节点的流程约增加 6000 次写入。
- 高频或大循环的流程可设置 `state_level=instance`(每个实例只写两次)或 `none`。
- 实施后用 flowapp 的 4 个流程实测耗时，结果写入 examples/README。
- 实测(Windows + Docker Desktop 中的 SQL Server)：单次写入约 6.5ms，高于上面的估算；其中约 4ms 为该环境提交事务刷日志的耗时(开启 `DELAYED_DURABILITY` 后约 2.6ms)。8 个节点执行的流程由 0ms 增加到约 110ms，21 个节点执行的流程增加约 320ms。

## 10. 测试与验证

单元测试(内存存储)：

- 线性流程：实例 running → completed；每个节点两次写入，`seq` / `from_seqs` 正确。
- fork / join：汇聚节点的 `from_seqs` 包含各到达分支。
- for / while：`parent_seq`、`call_index` 与迭代一致；break 后不再有新记录。
- groupaction：节点组中执行的 `parent_seq` 为 groupaction 的 `seq`。
- 同一节点被两条路径执行：生成两条独立记录。
- 节点返回 error、panic：节点 failed，实例 failed。
- 上下文取消、超时：最终状态仍能写入(canceled / failed)。
- 严格模式下存储写入失败的各个场景。
- 未配置存储：没有写入。
- 无法序列化的数据：记录占位，执行不受影响。
- 记录级别及流程级覆盖。

存储测试：memory / redis / xdb 现有测试按新的键调整；memory 的淘汰策略。

集成验证：

- flowapp 配置 xdb 状态存储(在 glowflow_example 库建表)，重跑 `requests.http` 的全部用例，检查两张表的记录。
- flowapp `/flow/run` 返回的 `trace` 改为从状态存储读取，移除自建的节点注册表包装(`examples/flowapp/modules/flow/trace`)。
- manager 执行历史页面查看实例详情。

## 11. 与阶段二(断点续跑)的衔接

本阶段的执行记录(输入、状态、调用关系)是续跑的基础，阶段二在此之上补充：

- 汇聚节点的到达记录、循环进度。
- 按实例当时的版本加载流程定义(仓储增加按版本加载)。
- 启动时扫描 running 实例，并通过租约(`executor` + 心跳)防止多个进程恢复同一实例。
- 节点声明能否安全重试，以及幂等键(`instance_id` + `seq` + `attempts`)。

## 12. 实施步骤

1. glow-flow：状态模型、存储接口、三种存储实现及 SQL 脚本、测试。
2. glow-flow：记录器、运行时与引擎集成、引擎选项、测试。
3. examples：flowapp 接入 xdb 状态存储，`trace` 改为读取执行记录，更新 README。
4. glow-flow-manager：执行历史适配。

每步单独提交。
