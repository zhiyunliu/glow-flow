package models

// RunFlowParams 执行流程
type RunFlowParams struct {
	Chain string `json:"chain" binding:"required"` // 流程ID
	Data  any    `json:"data"`                     // 消息数据
}

// ChainInfo 已加载的流程
type ChainInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Nodes   int    `json:"nodes"`
}

// ReloadResult 重新加载流程定义的结果；编译失败的流程不影响其他流程
type ReloadResult struct {
	Loaded []string          `json:"loaded"`
	Failed map[string]string `json:"failed,omitempty"` // 流程ID -> 错误信息
}

// RunResult 一次流程执行的结果
type RunResult struct {
	ChainID    string       `json:"chain_id"`
	InstanceID string       `json:"instance_id,omitempty"`
	Status     string       `json:"status,omitempty"` // 实例状态：completed/failed/canceled
	Error      string       `json:"error,omitempty"`  // 节点返回 error 或 panic 时的首个错误
	CostMs     int64        `json:"cost_ms"`
	Results    []any        `json:"results"` // 流程中 example.collect 节点的输出
	Trace      []TraceEvent `json:"trace"`   // 节点执行轨迹，按执行序号排列
}

// TraceEvent 一次节点执行，来自引擎写入状态存储的节点执行记录
type TraceEvent struct {
	Seq       int64    `json:"seq"`
	NodeID    string   `json:"node_id"`
	NodeName  string   `json:"node_name"`
	NodeType  string   `json:"node_type"`
	ParentSeq int64    `json:"parent_seq,omitempty"` // 由 for/while/groupaction 执行时调用方节点的 seq
	CallIndex *int     `json:"call_index,omitempty"` // 第几次被调用方执行，在循环中即迭代序号
	FromSeqs  []int64  `json:"from_seqs,omitempty"`  // 前驱执行的 seq；汇聚节点有多个
	Status    string   `json:"status"`
	Relations []string `json:"relations,omitempty"`
	End       bool     `json:"end,omitempty"`
	Output    any      `json:"output,omitempty"`
	Error     string   `json:"error,omitempty"`
	CostMs    int64    `json:"cost_ms"`
}
