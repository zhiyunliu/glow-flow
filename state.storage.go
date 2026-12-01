package glowflow

import (
	"context"
	"errors"
	"time"
)

var (
	ErrStateNotFound    = errors.New("state not found")
	DefaultStateStorage StateStorage
)

type InstanceStatus string

const (
	InstanceStatusPending   InstanceStatus = "pending"
	InstanceStatusRunning   InstanceStatus = "running"
	InstanceStatusPaused    InstanceStatus = "paused"
	InstanceStatusCompleted InstanceStatus = "completed"
	InstanceStatusFailed    InstanceStatus = "failed"
	InstanceStatusCanceled  InstanceStatus = "canceled"
)

type NodeStatus string

const (
	NodeStatusPending   NodeStatus = "pending"
	NodeStatusRunning   NodeStatus = "running"
	NodeStatusCompleted NodeStatus = "completed"
	NodeStatusFailed    NodeStatus = "failed"
	NodeStatusSkipped   NodeStatus = "skipped"
)

// InstanceState 流程实例状态
type InstanceState struct {
	InstanceID string         `json:"instance_id"`
	ChainID    string         `json:"chain_id"`
	Version    string         `json:"version"`
	Status     InstanceStatus `json:"status"`
	// CurrentNodeIDs 引擎执行过程中不维护，执行中的节点由状态为 running 的节点执行记录得出
	CurrentNodeIDs []string       `json:"current_node_ids,omitempty"`
	Variables      map[string]any `json:"variables,omitempty"`
	Input          any            `json:"input,omitempty"`    // 流程输入数据
	Executor       string         `json:"executor,omitempty"` // 执行进程标识 hostname:pid
	Error          string         `json:"error,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
	FinishedAt     *time.Time     `json:"finished_at,omitempty"`
}

// NodeState 一次节点执行的记录，由 (InstanceID, Seq) 唯一确定。
// 同一节点在一个实例中可能执行多次(循环体每次迭代、多条路径到达同一节点)，每次执行一条记录。
type NodeState struct {
	InstanceID string `json:"instance_id"`
	ChainID    string `json:"chain_id"`
	Version    string `json:"version"`
	NodeID     string `json:"node_id"`
	Seq        int64  `json:"seq"` // 实例内执行序号，从 1 递增
	// ParentSeq 通过 ExecuteNode 执行时(for/while 循环体、groupaction 节点组)调用方节点的执行序号；顶层执行为 0
	ParentSeq int64 `json:"parent_seq,omitempty"`
	// CallIndex 第几次被调用方执行，从 0 开始；在 for/while 中即迭代序号。ParentSeq 为 0 时无意义
	CallIndex int `json:"call_index"`
	// FromSeqs 前驱执行的序号：普通节点 1 个，汇聚节点为各到达分支；起始节点、ExecuteNode 执行的首个节点为空
	FromSeqs []int64    `json:"from_seqs,omitempty"`
	Status   NodeStatus `json:"status"`
	// Relations 节点执行结果的关系(RelationType 或 RelationTypes)
	Relations []string `json:"relations,omitempty"`
	End       bool     `json:"end,omitempty"` // 节点结束了所在分支(如 end 节点)
	Attempts  int      `json:"attempts"`
	// Input 输入消息数据；汇聚节点为 [{from_node_id, from_seq, data}]
	Input      any            `json:"input,omitempty"`
	Output     any            `json:"output,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	Error      string         `json:"error,omitempty"`
	StartedAt  *time.Time     `json:"started_at,omitempty"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
}

type InstanceStateFilter struct {
	ChainID  string
	Version  string
	Statuses []InstanceStatus
	Limit    int
	Offset   int
}

// NodeStateFilter 节点执行记录查询条件，空值条件不参与过滤；NodeID 为模糊匹配
type NodeStateFilter struct {
	InstanceID string
	ChainID    string
	NodeID     string
	Statuses   []NodeStatus
	Limit      int
	Offset     int
}

// StateStorage 执行状态存储
type StateStorage interface {
	SaveInstanceState(ctx context.Context, state InstanceState) error
	GetInstanceState(ctx context.Context, instanceID string) (InstanceState, error)
	// ListInstanceStates 按实例ID排序
	ListInstanceStates(ctx context.Context, filter InstanceStateFilter) ([]InstanceState, error)
	// DeleteInstanceState 删除实例状态及其全部节点执行记录
	DeleteInstanceState(ctx context.Context, instanceID string) error

	// SaveNodeState 按 (InstanceID, Seq) 写入节点执行记录，已存在时覆盖
	SaveNodeState(ctx context.Context, state NodeState) error
	GetNodeState(ctx context.Context, instanceID string, seq int64) (NodeState, error)
	// ListNodeStates 按实例ID、执行序号排序
	ListNodeStates(ctx context.Context, filter NodeStateFilter) ([]NodeState, error)
}
