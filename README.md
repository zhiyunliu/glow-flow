# glow-flow

`glow-flow` 是一个面向 Go 应用的可嵌入流程编排与任务调度引擎。流程以节点、连接和关系分支描述；引擎负责加载、编译、并行调度、状态记录及重载流程。

适合订单履约、设备告警、风控审批、数据处理、HTTP/RPC 编排、定时任务流式处理等需要可视化编排、分支控制或长期可追踪执行状态的场景。

## 项目简介

glow-flow 将流程定义与执行实现解耦：

- **流程定义**：由流程 ID、版本、节点、节点连接和扩展参数组成。
- **节点注册表**：不同节点类型提供构建逻辑和运行逻辑。
- **流程编译器**：校验节点引用和连接关系，生成可执行流程图。
- **流程调度器**：从起始节点并行执行分支，汇聚所需分支后继续执行。
- **状态存储**：可按实例或节点级别保存执行状态、执行轨迹和错误。
- **仓储扩展**：流程定义可来自 JSON 文件、数据库或自定义仓储。

项目使用 Go 模块组织，主要能力位于根包 `github.com/zhiyunliu/glow-flow`，各类可复用节点、仓储和状态存储位于 `contrib` 目录。

## 核心特性

- 支持流程版本管理；每次加载相同流程的新版本后，执行最新版本。
- 支持暂停、恢复、重载流程及按实例分配唯一执行 ID。
- 支持并行分支、条件分支、循环、汇聚、结束分支和子节点执行。
- 支持节点成功、失败、`true`、`false` 等关系路由。
- 支持流程、实例和节点级上下文数据。
- 支持表达式、模板、JavaScript 和 Lua 数据处理。
- 支持 HTTP、RPC、消息队列、数据库、命令、钉钉、邮件等动作节点。
- 支持内存、Redis、XDB 三类执行状态存储。
- 支持自定义节点、节点调用、编译器、调度器和仓储实现。
- 支持实例级、节点级和关闭状态记录，可按流程覆盖引擎配置。

## 架构说明

```text
ChainDefinition
      │
      ▼
ChainCompiler ── NodeRegistry ── NodeDescriptor / NodeFactory
      │
      ▼
CompiledChain
      │
      ▼
Dispatcher ── 并行执行起始节点 ── 节点关系路由 ── Join / 汇聚
      │
      ├── DataRepository：加载流程定义和基础设施配置
      └── StateStorage：保存实例状态和节点执行轨迹
```

一次执行从 `Dispatch` 开始：

1. 生成流程实例 ID 和消息对象。
2. 创建流程上下文和可选的状态记录器。
3. 编译后的流程从没有入边且未被其他节点引用的节点开始。
4. 节点产生关系结果后调度后续节点。
5. 所有分支结束后，返回首个节点执行错误和实例 ID。

## 环境要求

- Go 1.27 或更高版本
- 使用示例工程时，需要 Docker 与 Docker Compose
- Redis、SQL Server 等依赖取决于所选仓储和状态存储实现

## 快速开始

通过模块引用：

```bash
go get github.com/zhiyunliu/glow-flow
```

最小示例：

```go
package main

import (
	"context"
	"fmt"

	glowflow "github.com/zhiyunliu/glow-flow"
)

func main() {
	engine := glowflow.NewEngine()

	definition := glowflow.ChainDefinition{
		ID:      "demo",
		Version: "v1",
		Nodes: []glowflow.NodeDefinition{
			// 实际工程中应注册并使用内置或自定义节点。
		},
	}

	if err := engine.Load(definition); err != nil {
		panic(err)
	}

	instanceID, err := engine.Dispatch(
		context.Background(),
		"demo",
		map[string]any{"name": "glow-flow"},
	)
	fmt.Println(instanceID, err)
}
```

当流程包含节点时，需要导入相应节点实现包并确保节点工厂已注册。例如：

```go
import (
	_ "github.com/zhiyunliu/glow-flow/contrib/nodedescriptor/action"
	_ "github.com/zhiyunliu/glow-flow/contrib/nodedescriptor/filter"
	_ "github.com/zhiyunliu/glow-flow/contrib/nodedescriptor/logical"
	_ "github.com/zhiyunliu/glow-flow/contrib/nodedescriptor/transform"
)
```

## 流程定义

流程定义使用 `ChainDefinition` 描述：

```json
{
  "id": "device_alarm",
  "version": "v1",
  "metadata": {
    "name": "设备告警",
    "status": 1,
    "extparams": {
      "state_level": "node"
    }
  },
  "nodes": [
    {
      "id": "validate",
      "type": "exprfilter",
      "name": "校验设备数据",
      "extparams": {
        "expression": "msg.temperature >= 0"
      }
    },
    {
      "id": "notify",
      "type": "dingtalk",
      "name": "发送告警",
      "extparams": {}
    }
  ],
  "connections": [
    {
      "from_id": "validate",
      "to_id": "notify",
      "type": "true"
    }
  ]
}
```

主要结构：

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | string | 流程唯一标识 |
| `version` | string | 流程版本；加载同一流程的新版本后执行最新版本 |
| `metadata` | object | 名称、状态、布局和扩展参数 |
| `metadata.extparams.state_level` | string | 流程级状态记录级别，可覆盖引擎配置 |
| `nodes` | array | 节点定义，包含 ID、类型、名称和 `extparams` |
| `connections` | array | 节点连接；`from_id`、`to_id` 和关系 `type` |

节点或连接未指定关系时使用 `default`。过滤节点通常使用 `true`/`false`，动作节点通常使用 `success`/`failure`。

## 内置节点

### 流程控制

| 节点类型 | 功能 |
|---|---|
| `fork` | 并行启动多个分支 |
| `inclusive` | 同时走命中的多个关系分支 |
| `switch` | 按表达式或值匹配分支 |
| `join` | 汇聚到达的分支消息 |
| `for` | 按集合或次数重复执行节点 |
| `while` | 按条件重复执行节点 |
| `break` | 从循环中终止后续迭代 |
| `end` | 结束当前分支，不再执行后续节点 |
| `groupaction` | 执行一组节点并汇总结果 |

### 过滤与分支

| 节点类型 | 功能 |
|---|---|
| `exprfilter` | 使用 expr 表达式判断 `true`/`false` |
| `jsfilter` | 使用 JavaScript 执行过滤逻辑 |
| `luafilter` | 使用 Lua 执行过滤逻辑 |

脚本过滤器默认有执行超时保护，超时可作为节点执行配置调整。

### 数据转换

| 节点类型 | 功能 |
|---|---|
| `exprtransform` | 使用表达式生成新消息或字段映射 |
| `jstransform` | 使用 JavaScript 转换消息数据 |
| `template` | 使用模板渲染文本、JSON 或结构化数据 |

### 动作与外部调用

| 节点类型 | 功能 |
|---|---|
| `httpcall` | 调用 HTTP 接口 |
| `rpccall` | 调用 RPC 接口 |
| `mqp` | 发布消息到队列 |
| `xdb` | 执行数据库查询或操作 |
| `command` | 执行本地命令 |
| `delay` | 延迟后继续执行 |
| `dingtalk` | 调用钉钉机器人发送通知 |
| `email` | 发送邮件 |
| `custom` | 调用已注册的自定义节点 |

节点执行异常或业务失败时应通过流程的 `failure` 分支处理；`ExecuteResult.RelationTypes` 可同时指定多个关系分支，`ExecuteResult.End` 可结束当前分支。

## 状态存储

通过 `WithStateStorage` 配置状态存储：

```go
engine := glowflow.NewEngine(
	glowflow.WithStateStorage(memory.NewStateStorage()),
	glowflow.WithStateLevel(glowflow.StateLevelNode),
	glowflow.WithStateStrict(false),
	glowflow.WithStateWriteTimeout(5*time.Second),
)
```

支持的记录级别：

| 级别 | 保存内容 |
|---|---|
| `none` | 不记录实例或节点状态 |
| `instance` | 保存流程实例状态，不保存每次节点执行记录 |
| `node` | 保存实例状态以及每次节点执行状态和轨迹（默认） |

流程可在 `metadata.extparams.state_level` 中覆盖引擎级别。无效值按 `node` 处理。

严格模式开启后，实例或节点状态写入失败会直接影响流程执行；关闭严格模式时，状态写入失败只记录日志，不中断流程。

内置状态存储：

- `contrib/statestorage/memory`：进程内存储，适合开发和测试。
- `contrib/statestorage/redis`：Redis 存储。
- `contrib/statestorage/xdb`：基于 XDB 的关系数据库存储。

`StateStorage` 可查询实例列表、节点轨迹、实例状态和节点状态，也可删除实例及其全部节点记录。

## 流程与基础设施仓储

`DataRepository` 提供流程定义和基础设施配置加载能力：

- `contrib/repository/jsonfile`：读取工作目录下的 JSON 流程定义与 `basic.infra.json`，并监听文件变化后重新加载。
- `contrib/repository/xdb`：从数据库加载流程定义、节点、连接和基础设施配置。
- 自定义仓储：实现 `DataRepository` 接口即可接入配置中心、数据库或其他存储。

默认仓储和状态存储由 `defaults` 包初始化：JSON 文件仓储与内存状态存储。

## 扩展方式

### 自定义节点

实现节点工厂并注册到 `NodeRegistry`：

```go
descriptor := &glowflow.NodeDescriptor{
	Type: "example.collect",
	Factory: glowflow.NodeFactoryFunc(func(def glowflow.NodeDefinition) (glowflow.CompiledNode, error) {
		// 创建并返回 CompiledNode
		return nil, nil
	}),
}

if err := glowflow.DefaultRegistry.Register(descriptor); err != nil {
	panic(err)
}
```

自定义节点可实现：

- `CompiledNode.Execute`：执行普通节点逻辑。
- `JoinNode`：汇聚并处理多个分支的消息。
- `NodeReferrer`：声明节点引用的其他节点，用于循环或节点组。

### 自定义引擎组件

还可通过 `Option` 替换：

- `WithRegistry`：自定义节点注册表
- `WithChainCompiler`：自定义流程编译器
- `WithDispatcher`：自定义流程调度器
- `WithDataRepository`：自定义流程仓储
- `WithStateStorage`：自定义状态存储

## 示例

仓库包含一个完整的 [examples](./examples/) 示例工程：

| 模块 | 功能 |
|---|---|
| `examples/flowapp` | 示例业务服务，通过 HTTP/MQC 执行流程并读取执行轨迹 |
| `examples/mockhttp` | 模拟会员、短信和钉钉等 HTTP 服务 |
| `examples/mockrpc` | 模拟风控、库存和积分等 RPC 服务 |

示例流程位于 `examples/flowapp/glowflow/`，覆盖订单创建、订单履约、设备告警、订单查询和流式任务等场景。

运行说明、接口、数据库初始化和模拟数据请查看 [examples/README.md](./examples/README.md)。

配套的可视化流程管理工程为 [glow-flow-manager](https://github.com/zhiyunliu/glow-flow-manager)。

## 测试

```bash
go test ./...
```

## 许可证

本项目采用 [MIT License](./LICENSE)。
