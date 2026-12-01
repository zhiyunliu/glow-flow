package glowflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// StateLevel 执行状态记录级别
type StateLevel string

const (
	StateLevelNone     StateLevel = "none"     // 不记录
	StateLevelInstance StateLevel = "instance" // 只记录实例状态
	StateLevelNode     StateLevel = "node"     // 记录实例状态及每次节点执行
)

// StateLevelParam 流程 metadata.extparams 中覆盖引擎记录级别的参数名，取值 none/instance/node
const StateLevelParam = "state_level"

const defaultStateWriteTimeout = 5 * time.Second

// ParseStateLevel 解析记录级别(不区分大小写)
func ParseStateLevel(s string) (StateLevel, error) {
	level := StateLevel(strings.ToLower(strings.TrimSpace(s)))
	switch level {
	case StateLevelNone, StateLevelInstance, StateLevelNode:
		return level, nil
	}
	return "", fmt.Errorf("invalid state level %q, want none/instance/node", s)
}

// chainStateLevel 读取流程定义中覆盖的记录级别；未设置时返回空
func chainStateLevel(def ChainDefinition) (StateLevel, error) {
	val, ok := def.Metadata.ExtParams[StateLevelParam]
	if !ok || val == nil {
		return "", nil
	}
	text, ok := val.(string)
	if !ok {
		return "", fmt.Errorf("chain %s: %s must be a string", def.ID, StateLevelParam)
	}
	if strings.TrimSpace(text) == "" {
		return "", nil
	}
	level, err := ParseStateLevel(text)
	if err != nil {
		return "", fmt.Errorf("chain %s: %s: %w", def.ID, StateLevelParam, err)
	}
	return level, nil
}

// executorID 执行进程标识 hostname:pid
var executorID = sync.OnceValue(func() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("%s:%d", host, os.Getpid())
})

// instanceRecorder 记录一个流程实例的执行状态：Engine.Dispatch 创建并通过上下文传给运行时。
// 写入不受流程上下文取消的影响(流程超时或取消后仍能写入最终状态)，单次写入超时由 timeout 控制；
// 写入失败时记录日志，严格模式下中断执行。
type instanceRecorder struct {
	storage StateStorage
	level   StateLevel
	strict  bool
	timeout time.Duration
	state   InstanceState
	seq     atomic.Int64 // 节点执行序号
}

// nodeExec 一次节点执行的记录
type nodeExec struct {
	seq   int64
	state NodeState
	calls atomic.Int32 // 该执行通过 ExecuteNode 发起的调用次数，用于分配被调用执行的 call_index
}

// joinInputState 汇聚节点执行记录中的一个输入
type joinInputState struct {
	FromNodeID string          `json:"from_node_id"`
	FromSeq    int64           `json:"from_seq"`
	Data       json.RawMessage `json:"data"`
}

type recorderKey struct{}

type execKey struct{}

// execContext 将当前节点执行记录附加到节点收到的上下文，ExecuteNode 据此得到调用方
type execContext struct {
	Context
	exec *nodeExec
}

func (c *execContext) Value(key any) any {
	if _, ok := key.(execKey); ok {
		return c.exec
	}
	return c.Context.Value(key)
}

func withRecorder(ctx context.Context, rec *instanceRecorder) context.Context {
	return context.WithValue(ctx, recorderKey{}, rec)
}

// nodeRecorderFrom 返回记录节点执行的记录器；记录级别不是 node 时返回 nil
func nodeRecorderFrom(ctx context.Context) *instanceRecorder {
	rec, _ := ctx.Value(recorderKey{}).(*instanceRecorder)
	if rec == nil || rec.level != StateLevelNode {
		return nil
	}
	return rec
}

func execFrom(ctx context.Context) *nodeExec {
	exec, _ := ctx.Value(execKey{}).(*nodeExec)
	return exec
}

// start 写入实例开始状态；严格模式下写入失败返回错误
func (r *instanceRecorder) start(ctx Context, data any) error {
	if r == nil {
		return nil
	}
	now := time.Now()
	r.state.Status = InstanceStatusRunning
	r.state.Executor = executorID()
	r.state.CreatedAt = now
	r.state.UpdatedAt = now
	if raw := snapshot(data); raw != nil {
		r.state.Input = raw
	}
	state := r.state
	return r.write(ctx, "save instance state", func(c context.Context) error {
		return r.storage.SaveInstanceState(c, state)
	})
}

// finish 写入实例结束状态；写入失败只记录日志
func (r *instanceRecorder) finish(ctx Context, err error) {
	if r == nil {
		return
	}
	now := time.Now()
	r.state.Status = instanceStatusOf(err)
	r.state.Error = errorText(err)
	r.state.UpdatedAt = now
	r.state.FinishedAt = &now
	state := r.state
	_ = r.write(ctx, "save instance state", func(c context.Context) error {
		return r.storage.SaveInstanceState(c, state)
	})
}

// newExec 分配执行序号并创建节点执行记录
func (r *instanceRecorder) newExec(nodeID string, parentSeq int64, callIndex int, fromSeqs []int64, input any) *nodeExec {
	seq := r.seq.Add(1)
	return &nodeExec{seq: seq, state: NodeState{
		InstanceID: r.state.InstanceID,
		ChainID:    r.state.ChainID,
		Version:    r.state.Version,
		NodeID:     nodeID,
		Seq:        seq,
		ParentSeq:  parentSeq,
		CallIndex:  callIndex,
		FromSeqs:   fromSeqs,
		Attempts:   1,
		Input:      input,
	}}
}

// nodeStarted 写入节点开始执行；严格模式下写入失败返回错误
func (r *instanceRecorder) nodeStarted(ctx Context, e *nodeExec) error {
	now := time.Now()
	e.state.Status = NodeStatusRunning
	e.state.StartedAt = &now
	state := e.state
	err := r.write(ctx, "save node state", func(c context.Context) error {
		return r.storage.SaveNodeState(c, state)
	})
	// 执行结果中的开始时间取写入完成后，节点耗时不含状态写入
	started := time.Now()
	e.state.StartedAt = &started
	return err
}

// nodeFinished 写入节点执行结果，output 为输出消息数据的快照；严格模式下写入失败返回错误
func (r *instanceRecorder) nodeFinished(ctx Context, e *nodeExec, result ExecuteResult, err error, output json.RawMessage) error {
	now := time.Now()
	e.state.Status = NodeStatusCompleted
	if err != nil {
		e.state.Status = NodeStatusFailed
	}
	e.state.Error = errorText(err)
	e.state.Relations = relationsOf(result)
	e.state.End = result.End
	if output != nil {
		e.state.Output = output
	}
	e.state.FinishedAt = &now
	state := e.state
	return r.write(ctx, "save node state", func(c context.Context) error {
		return r.storage.SaveNodeState(c, state)
	})
}

func (r *instanceRecorder) write(ctx Context, what string, fn func(context.Context) error) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.timeout)
	defer cancel()
	err := fn(wctx)
	if err == nil {
		return nil
	}
	GetLogger(ctx).Errorf("glowflow %s failed, instance:%s, err:%v", what, r.state.InstanceID, err)
	if r.strict {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func instanceStatusOf(err error) InstanceStatus {
	switch {
	case err == nil:
		return InstanceStatusCompleted
	case errors.Is(err, context.Canceled):
		return InstanceStatusCanceled
	default:
		return InstanceStatusFailed
	}
}

func relationsOf(result ExecuteResult) []string {
	if len(result.RelationTypes) > 0 {
		return append([]string(nil), result.RelationTypes...)
	}
	if result.RelationType != "" {
		return []string{result.RelationType}
	}
	return nil
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func messageData(msg *Message) any {
	if msg == nil {
		return nil
	}
	return msg.Data
}

// snapshot 将数据序列化为 JSON 快照，之后修改原数据不影响已记录的内容；数据为 nil 时返回 nil，
// 无法序列化时返回错误占位
func snapshot(data any) (raw json.RawMessage) {
	if data == nil {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			raw = errorSnapshot(fmt.Errorf("panic: %v", r))
		}
	}()
	raw, err := json.Marshal(data)
	if err != nil {
		return errorSnapshot(err)
	}
	return raw
}

func errorSnapshot(err error) json.RawMessage {
	raw, _ := json.Marshal(map[string]string{"_error": err.Error()})
	return raw
}
