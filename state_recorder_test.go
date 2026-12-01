package glowflow_test

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	glowflow "github.com/zhiyunliu/glow-flow"
	_ "github.com/zhiyunliu/glow-flow/contrib/nodedescriptor/logical"
	"github.com/zhiyunliu/glow-flow/contrib/statestorage/memory"
	"github.com/zhiyunliu/golibs/xtypes"
)

// ---------------------------------------------------------------------------
// 测试节点 t.state：
//   - set：输出数据(默认输出输入消息)
//   - relation：返回的关系，默认 success
//   - fail：返回该错误
//   - panic：panic 该值
//   - end：结束分支
//   - wait：等待上下文结束后返回其错误

const stateNodeType = "t.state"

type stateNode struct {
	glowflow.Node
	params   xtypes.XMap
	executed *executions
}

func (n *stateNode) Execute(ctx glowflow.Context, msg *glowflow.Message) (glowflow.ExecuteResult, error) {
	n.executed.add(n.Id())
	switch {
	case n.params.GetString("panic") != "":
		panic(n.params.GetString("panic"))
	case n.params.GetString("fail") != "":
		return glowflow.ExecuteResult{}, errors.New(n.params.GetString("fail"))
	case n.params.GetBool("wait"):
		<-ctx.Done()
		return glowflow.ExecuteResult{}, ctx.Err()
	}
	out := msg
	if set, ok := n.params["set"]; ok {
		out = glowflow.NewMessage(msg.MsgId, set)
	}
	relation := n.params.GetString("relation")
	if relation == "" {
		relation = "success"
	}
	return glowflow.ExecuteResult{RelationType: relation, End: n.params.GetBool("end"), Msg: out}, nil
}

type executions struct {
	mu     sync.Mutex
	counts map[string]int
}

func (e *executions) add(nodeID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.counts[nodeID]++
}

func (e *executions) count(nodeID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.counts[nodeID]
}

// newStateEngine 创建使用内置节点及 t.state 节点的引擎，并加载流程
func newStateEngine(t *testing.T, chain glowflow.ChainDefinition, opts ...glowflow.Option) (*glowflow.Engine, *executions) {
	t.Helper()
	registry := glowflow.NewNodeRegistry()
	for _, desc := range glowflow.DefaultRegistry.List() {
		if err := registry.Register(desc); err != nil {
			t.Fatalf("register %s: %v", desc.Type, err)
		}
	}
	executed := &executions{counts: map[string]int{}}
	err := registry.Register(&glowflow.NodeDescriptor{
		Type: stateNodeType,
		Factory: glowflow.NodeFactoryFunc(func(def glowflow.NodeDefinition) (glowflow.CompiledNode, error) {
			return &stateNode{Node: def, params: def.ExtParams, executed: executed}, nil
		}),
	})
	if err != nil {
		t.Fatalf("register %s: %v", stateNodeType, err)
	}
	engine := glowflow.NewEngine(append([]glowflow.Option{glowflow.WithRegistry(registry)}, opts...)...)
	if err := engine.Load(chain); err != nil {
		t.Fatalf("load chain: %v", err)
	}
	return engine, executed
}

func chainOf(nodes []glowflow.NodeDefinition, conns ...glowflow.ConnectionDefinition) glowflow.ChainDefinition {
	return glowflow.ChainDefinition{ID: "state-flow", Version: "v1", Nodes: nodes, Connections: conns}
}

func nodeDef(id string, nodeType string, params map[string]any) glowflow.NodeDefinition {
	return glowflow.NodeDefinition{ID: id, NodeType: nodeType, ExtParams: xtypes.XMap(params)}
}

func conn(from string, to string) glowflow.ConnectionDefinition {
	return glowflow.ConnectionDefinition{FromID: from, ToID: to, Type: "success"}
}

func nodeStates(t *testing.T, storage glowflow.StateStorage, instanceID string) []glowflow.NodeState {
	t.Helper()
	states, err := storage.ListNodeStates(context.Background(), glowflow.NodeStateFilter{InstanceID: instanceID})
	if err != nil {
		t.Fatalf("list node states: %v", err)
	}
	for i, state := range states {
		if state.Seq != int64(i+1) {
			t.Fatalf("node state seqs are not consecutive: %#v", states)
		}
	}
	return states
}

func statesOf(states []glowflow.NodeState, nodeID string) []glowflow.NodeState {
	var result []glowflow.NodeState
	for _, state := range states {
		if state.NodeID == nodeID {
			result = append(result, state)
		}
	}
	return result
}

func instanceState(t *testing.T, storage glowflow.StateStorage, instanceID string) glowflow.InstanceState {
	t.Helper()
	state, err := storage.GetInstanceState(context.Background(), instanceID)
	if err != nil {
		t.Fatalf("get instance state: %v", err)
	}
	return state
}

func requireCompleted(t *testing.T, state glowflow.NodeState) {
	t.Helper()
	if state.Status != glowflow.NodeStatusCompleted || state.Attempts != 1 || state.Error != "" ||
		state.StartedAt == nil || state.FinishedAt == nil || state.FinishedAt.Before(*state.StartedAt) {
		t.Fatalf("node %s#%d is not completed: %#v", state.NodeID, state.Seq, state)
	}
}

// ---------------------------------------------------------------------------

func TestStateRecordsLinearFlow(t *testing.T) {
	storage := memory.NewStateStorage()
	engine, _ := newStateEngine(t, chainOf([]glowflow.NodeDefinition{
		nodeDef("a", stateNodeType, map[string]any{"set": map[string]any{"n": 1}}),
		nodeDef("b", stateNodeType, map[string]any{"end": true}),
	}, conn("a", "b")), glowflow.WithStateStorage(storage))

	instanceID, err := engine.Dispatch(context.Background(), "state-flow", map[string]any{"in": "x"})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}

	inst := instanceState(t, storage, instanceID)
	if inst.Status != glowflow.InstanceStatusCompleted || inst.ChainID != "state-flow" || inst.Version != "v1" || inst.Error != "" {
		t.Fatalf("instance state = %#v", inst)
	}
	if !reflect.DeepEqual(inst.Input, map[string]any{"in": "x"}) {
		t.Fatalf("instance input = %#v", inst.Input)
	}
	if inst.Executor == "" || inst.CreatedAt.IsZero() || inst.FinishedAt == nil || inst.FinishedAt.Before(inst.CreatedAt) {
		t.Fatalf("instance executor/time = %#v", inst)
	}

	states := nodeStates(t, storage, instanceID)
	if len(states) != 2 {
		t.Fatalf("node states = %#v, want 2", states)
	}
	a, b := states[0], states[1]
	requireCompleted(t, a)
	requireCompleted(t, b)
	if a.NodeID != "a" || a.FromSeqs != nil || a.ParentSeq != 0 || a.ChainID != "state-flow" || a.Version != "v1" {
		t.Fatalf("node a = %#v", a)
	}
	if !reflect.DeepEqual(a.Input, map[string]any{"in": "x"}) || !reflect.DeepEqual(a.Output, map[string]any{"n": float64(1)}) ||
		!reflect.DeepEqual(a.Relations, []string{"success"}) || a.End {
		t.Fatalf("node a input/output/relations = %#v", a)
	}
	if b.NodeID != "b" || !reflect.DeepEqual(b.FromSeqs, []int64{1}) || !b.End ||
		!reflect.DeepEqual(b.Input, map[string]any{"n": float64(1)}) || !reflect.DeepEqual(b.Output, map[string]any{"n": float64(1)}) {
		t.Fatalf("node b = %#v", b)
	}
}

func TestStateRecordsForkJoinAndRepeatedNode(t *testing.T) {
	storage := memory.NewStateStorage()
	// f 分叉到 x、y，二者汇聚到 j；x、y 同时连到非汇聚节点 d，d 执行两次
	engine, _ := newStateEngine(t, chainOf([]glowflow.NodeDefinition{
		nodeDef("f", "fork", nil),
		nodeDef("x", stateNodeType, map[string]any{"set": "X"}),
		nodeDef("y", stateNodeType, map[string]any{"set": "Y"}),
		nodeDef("j", "join", nil),
		nodeDef("d", stateNodeType, nil),
	}, conn("f", "x"), conn("f", "y"), conn("x", "j"), conn("y", "j"), conn("x", "d"), conn("y", "d")),
		glowflow.WithStateStorage(storage))

	instanceID, err := engine.Dispatch(context.Background(), "state-flow", "in")
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	states := nodeStates(t, storage, instanceID)
	f, x, y, j, d := statesOf(states, "f"), statesOf(states, "x"), statesOf(states, "y"), statesOf(states, "j"), statesOf(states, "d")
	if len(f) != 1 || len(x) != 1 || len(y) != 1 || len(j) != 1 || len(d) != 2 {
		t.Fatalf("node states = %#v", states)
	}
	for _, state := range states {
		requireCompleted(t, state)
	}
	if !reflect.DeepEqual(x[0].FromSeqs, []int64{f[0].Seq}) || !reflect.DeepEqual(y[0].FromSeqs, []int64{f[0].Seq}) {
		t.Fatalf("x/y from seqs = %v / %v, want [%d]", x[0].FromSeqs, y[0].FromSeqs, f[0].Seq)
	}

	joinFrom := append([]int64(nil), j[0].FromSeqs...)
	sort.Slice(joinFrom, func(a, b int) bool { return joinFrom[a] < joinFrom[b] })
	if want := []int64{min(x[0].Seq, y[0].Seq), max(x[0].Seq, y[0].Seq)}; !reflect.DeepEqual(joinFrom, want) {
		t.Fatalf("join from seqs = %v, want %v", j[0].FromSeqs, want)
	}
	inputs, ok := j[0].Input.([]any)
	if !ok || len(inputs) != 2 {
		t.Fatalf("join input = %#v, want 2 inputs", j[0].Input)
	}
	got := map[string]any{}
	for _, item := range inputs {
		in := item.(map[string]any)
		got[in["from_node_id"].(string)] = []any{in["from_seq"], in["data"]}
	}
	want := map[string]any{"x": []any{float64(x[0].Seq), "X"}, "y": []any{float64(y[0].Seq), "Y"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("join inputs = %#v, want %#v", got, want)
	}

	dFrom := []int64{d[0].FromSeqs[0], d[1].FromSeqs[0]}
	sort.Slice(dFrom, func(a, b int) bool { return dFrom[a] < dFrom[b] })
	if !reflect.DeepEqual(dFrom, joinFrom) {
		t.Fatalf("d from seqs = %v, want one record per path %v", dFrom, joinFrom)
	}
}

func TestStateRecordsLoopAndGroupCalls(t *testing.T) {
	for _, mode := range []string{"merge", "async"} {
		t.Run(mode, func(t *testing.T) {
			storage := memory.NewStateStorage()
			engine, _ := newStateEngine(t, chainOf([]glowflow.NodeDefinition{
				nodeDef("l", "for", map[string]any{"range": "msg.items", "do": "body", "mode": mode}),
				nodeDef("body", stateNodeType, nil),
				nodeDef("body2", stateNodeType, nil),
				nodeDef("g", "groupaction", map[string]any{"nodeids": []any{"g1", "g2"}}),
				nodeDef("g1", stateNodeType, nil),
				nodeDef("g2", stateNodeType, nil),
			}, conn("body", "body2"), conn("l", "g")), glowflow.WithStateStorage(storage))

			instanceID, err := engine.Dispatch(context.Background(), "state-flow", map[string]any{"items": []any{"i0", "i1", "i2"}})
			if err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			states := nodeStates(t, storage, instanceID)
			l, g := statesOf(states, "l"), statesOf(states, "g")
			if len(l) != 1 || len(g) != 1 || l[0].ParentSeq != 0 || !reflect.DeepEqual(g[0].FromSeqs, []int64{l[0].Seq}) {
				t.Fatalf("loop/group states = %#v / %#v", l, g)
			}

			body, body2 := statesOf(states, "body"), statesOf(states, "body2")
			if len(body) != 3 || len(body2) != 3 {
				t.Fatalf("body states = %d, body2 states = %d, want 3", len(body), len(body2))
			}
			bodyByIndex := map[int]glowflow.NodeState{}
			for _, state := range body {
				requireCompleted(t, state)
				if state.ParentSeq != l[0].Seq || state.FromSeqs != nil {
					t.Fatalf("body state = %#v, want parent %d without from", state, l[0].Seq)
				}
				bodyByIndex[state.CallIndex] = state
			}
			for i, item := range []string{"i0", "i1", "i2"} {
				if state, ok := bodyByIndex[i]; !ok || state.Input != item {
					t.Fatalf("iteration %d body state = %#v, want input %s", i, state, item)
				}
			}
			for _, state := range body2 {
				requireCompleted(t, state)
				parent := bodyByIndex[state.CallIndex]
				if state.ParentSeq != l[0].Seq || !reflect.DeepEqual(state.FromSeqs, []int64{parent.Seq}) {
					t.Fatalf("body2 state = %#v, want from body #%d of the same iteration", state, parent.Seq)
				}
			}

			calls := map[int]string{}
			for _, id := range []string{"g1", "g2"} {
				group := statesOf(states, id)
				if len(group) != 1 || group[0].ParentSeq != g[0].Seq {
					t.Fatalf("group node %s states = %#v, want parent %d", id, group, g[0].Seq)
				}
				calls[group[0].CallIndex] = id
			}
			if len(calls) != 2 || calls[0] == "" || calls[1] == "" {
				t.Fatalf("group call indexes = %#v, want 0 and 1", calls)
			}
		})
	}
}

func TestStateRecordsFailures(t *testing.T) {
	storage := memory.NewStateStorage()
	engine, _ := newStateEngine(t, chainOf([]glowflow.NodeDefinition{
		nodeDef("a", "fork", nil),
		nodeDef("bad", stateNodeType, map[string]any{"fail": "boom"}),
		nodeDef("crash", stateNodeType, map[string]any{"panic": "oops"}),
	}, conn("a", "bad"), conn("a", "crash")), glowflow.WithStateStorage(storage))

	instanceID, err := engine.Dispatch(context.Background(), "state-flow", "in")
	if err == nil {
		t.Fatal("dispatch error = nil, want node error")
	}
	if instanceID == "" {
		t.Fatal("dispatch should return instance ID on node error")
	}
	inst := instanceState(t, storage, instanceID)
	if inst.Status != glowflow.InstanceStatusFailed || inst.Error != err.Error() || inst.FinishedAt == nil {
		t.Fatalf("instance state = %#v, want failed with %q", inst, err)
	}
	states := nodeStates(t, storage, instanceID)
	bad, crash := statesOf(states, "bad"), statesOf(states, "crash")
	if len(bad) != 1 || bad[0].Status != glowflow.NodeStatusFailed || bad[0].Error != "boom" || bad[0].FinishedAt == nil {
		t.Fatalf("bad state = %#v", bad)
	}
	if len(crash) != 1 || crash[0].Status != glowflow.NodeStatusFailed || !strings.HasPrefix(crash[0].Error, "panic: oops") {
		t.Fatalf("crash state = %#v", crash)
	}
}

func TestStateRecordsFinalStateAfterContextEnds(t *testing.T) {
	tests := []struct {
		name   string
		ctx    func() (context.Context, context.CancelFunc)
		status glowflow.InstanceStatus
		errMsg string
	}{
		{
			name: "canceled",
			ctx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				time.AfterFunc(30*time.Millisecond, cancel)
				return ctx, cancel
			},
			status: glowflow.InstanceStatusCanceled,
			errMsg: context.Canceled.Error(),
		},
		{
			name: "timeout",
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 30*time.Millisecond)
			},
			status: glowflow.InstanceStatusFailed,
			errMsg: context.DeadlineExceeded.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := memory.NewStateStorage()
			engine, _ := newStateEngine(t, chainOf([]glowflow.NodeDefinition{
				nodeDef("w", stateNodeType, map[string]any{"wait": true}),
			}), glowflow.WithStateStorage(storage))
			ctx, cancel := tt.ctx()
			defer cancel()

			instanceID, err := engine.Dispatch(ctx, "state-flow", "in")
			if err == nil || instanceID == "" {
				t.Fatalf("dispatch = %q, %v, want instance ID and error", instanceID, err)
			}
			if inst := instanceState(t, storage, instanceID); inst.Status != tt.status {
				t.Fatalf("instance status = %s, want %s", inst.Status, tt.status)
			}
			states := nodeStates(t, storage, instanceID)
			if len(states) != 1 || states[0].Status != glowflow.NodeStatusFailed || states[0].Error != tt.errMsg {
				t.Fatalf("node states = %#v, want failed with %q", states, tt.errMsg)
			}
		})
	}
}

func TestStateLevels(t *testing.T) {
	nodes := []glowflow.NodeDefinition{nodeDef("a", stateNodeType, nil)}
	tests := []struct {
		name          string
		engineLevel   glowflow.StateLevel
		chainLevel    any
		wantInstance  bool
		wantNodeCount int
	}{
		{name: "default node", wantInstance: true, wantNodeCount: 1},
		{name: "engine instance", engineLevel: glowflow.StateLevelInstance, wantInstance: true},
		{name: "engine none", engineLevel: glowflow.StateLevelNone},
		{name: "chain none overrides engine", chainLevel: "none"},
		{name: "chain instance overrides engine", chainLevel: "Instance", wantInstance: true},
		{name: "chain node overrides engine", engineLevel: glowflow.StateLevelNone, chainLevel: "node", wantInstance: true, wantNodeCount: 1},
		{name: "chain empty uses engine", engineLevel: glowflow.StateLevelInstance, chainLevel: "", wantInstance: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := memory.NewStateStorage()
			chain := chainOf(nodes)
			if tt.chainLevel != nil {
				chain.Metadata.ExtParams = map[string]any{glowflow.StateLevelParam: tt.chainLevel}
			}
			opts := []glowflow.Option{glowflow.WithStateStorage(storage)}
			if tt.engineLevel != "" {
				opts = append(opts, glowflow.WithStateLevel(tt.engineLevel))
			}
			engine, executed := newStateEngine(t, chain, opts...)
			instanceID, err := engine.Dispatch(context.Background(), "state-flow", "in")
			if err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			if executed.count("a") != 1 {
				t.Fatalf("node a executed %d times", executed.count("a"))
			}
			_, err = storage.GetInstanceState(context.Background(), instanceID)
			if gotInstance := err == nil; gotInstance != tt.wantInstance {
				t.Fatalf("instance state recorded = %v, want %v (err %v)", gotInstance, tt.wantInstance, err)
			}
			if got := len(nodeStates(t, storage, instanceID)); got != tt.wantNodeCount {
				t.Fatalf("node states = %d, want %d", got, tt.wantNodeCount)
			}
		})
	}

	chain := chainOf(nodes)
	chain.Metadata.ExtParams = map[string]any{glowflow.StateLevelParam: "verbose"}
	if err := glowflow.NewEngine().Load(chain); err == nil || !strings.Contains(err.Error(), glowflow.StateLevelParam) {
		t.Fatalf("load chain with invalid state level error = %v", err)
	}
}

// failingStorage 按配置使写入失败的状态存储
type failingStorage struct {
	glowflow.StateStorage
	failInstance bool
	failNode     func(state glowflow.NodeState) bool
}

var errStorageDown = errors.New("storage down")

func (s *failingStorage) SaveInstanceState(ctx context.Context, state glowflow.InstanceState) error {
	if s.failInstance {
		return errStorageDown
	}
	return s.StateStorage.SaveInstanceState(ctx, state)
}

func (s *failingStorage) SaveNodeState(ctx context.Context, state glowflow.NodeState) error {
	if s.failNode != nil && s.failNode(state) {
		return errStorageDown
	}
	return s.StateStorage.SaveNodeState(ctx, state)
}

func TestStateWriteFailures(t *testing.T) {
	nodes := []glowflow.NodeDefinition{nodeDef("a", stateNodeType, nil), nodeDef("b", stateNodeType, nil)}
	conns := []glowflow.ConnectionDefinition{conn("a", "b")}
	failRunningB := func(state glowflow.NodeState) bool {
		return state.NodeID == "b" && state.Status == glowflow.NodeStatusRunning
	}
	failFinishedA := func(state glowflow.NodeState) bool {
		return state.NodeID == "a" && state.Status == glowflow.NodeStatusCompleted
	}

	t.Run("non-strict continues", func(t *testing.T) {
		storage := &failingStorage{StateStorage: memory.NewStateStorage(), failInstance: true, failNode: func(glowflow.NodeState) bool { return true }}
		engine, executed := newStateEngine(t, chainOf(nodes, conns...), glowflow.WithStateStorage(storage))
		if _, err := engine.Dispatch(context.Background(), "state-flow", "in"); err != nil {
			t.Fatalf("dispatch: %v", err)
		}
		if executed.count("a") != 1 || executed.count("b") != 1 {
			t.Fatalf("executed = %#v, want all nodes", executed.counts)
		}
	})

	t.Run("strict instance", func(t *testing.T) {
		storage := &failingStorage{StateStorage: memory.NewStateStorage(), failInstance: true}
		engine, executed := newStateEngine(t, chainOf(nodes, conns...), glowflow.WithStateStorage(storage), glowflow.WithStateStrict(true))
		instanceID, err := engine.Dispatch(context.Background(), "state-flow", "in")
		if !errors.Is(err, errStorageDown) || instanceID == "" {
			t.Fatalf("dispatch = %q, %v, want instance ID and storage error", instanceID, err)
		}
		if executed.count("a") != 0 {
			t.Fatal("flow should not run when instance state cannot be saved")
		}
	})

	t.Run("strict node running", func(t *testing.T) {
		storage := &failingStorage{StateStorage: memory.NewStateStorage(), failNode: failRunningB}
		engine, executed := newStateEngine(t, chainOf(nodes, conns...), glowflow.WithStateStorage(storage), glowflow.WithStateStrict(true))
		instanceID, err := engine.Dispatch(context.Background(), "state-flow", "in")
		if !errors.Is(err, errStorageDown) {
			t.Fatalf("dispatch error = %v, want storage error", err)
		}
		if executed.count("a") != 1 || executed.count("b") != 0 {
			t.Fatalf("executed = %#v, want b not executed", executed.counts)
		}
		if inst := instanceState(t, storage, instanceID); inst.Status != glowflow.InstanceStatusFailed {
			t.Fatalf("instance status = %s, want failed", inst.Status)
		}
		b := statesOf(nodeStates(t, storage, instanceID), "b")
		if len(b) != 1 || b[0].Status != glowflow.NodeStatusFailed || !strings.Contains(b[0].Error, errStorageDown.Error()) {
			t.Fatalf("b state = %#v, want failed with storage error", b)
		}
	})

	t.Run("strict node finished", func(t *testing.T) {
		storage := &failingStorage{StateStorage: memory.NewStateStorage(), failNode: failFinishedA}
		engine, executed := newStateEngine(t, chainOf(nodes, conns...), glowflow.WithStateStorage(storage), glowflow.WithStateStrict(true))
		if _, err := engine.Dispatch(context.Background(), "state-flow", "in"); !errors.Is(err, errStorageDown) {
			t.Fatalf("dispatch error = %v, want storage error", err)
		}
		if executed.count("a") != 1 || executed.count("b") != 0 {
			t.Fatalf("executed = %#v, want branch ended after a", executed.counts)
		}
	})
}

// slowStorage 写入节点 running 状态时延迟
type slowStorage struct {
	glowflow.StateStorage
	delay time.Duration
}

func (s *slowStorage) SaveNodeState(ctx context.Context, state glowflow.NodeState) error {
	if state.Status == glowflow.NodeStatusRunning {
		time.Sleep(s.delay)
	}
	return s.StateStorage.SaveNodeState(ctx, state)
}

func TestStateNodeDurationExcludesStateWrite(t *testing.T) {
	const delay = 80 * time.Millisecond
	storage := &slowStorage{StateStorage: memory.NewStateStorage(), delay: delay}
	engine, _ := newStateEngine(t, chainOf([]glowflow.NodeDefinition{nodeDef("a", stateNodeType, nil)}), glowflow.WithStateStorage(storage))

	instanceID, err := engine.Dispatch(context.Background(), "state-flow", "in")
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	states := nodeStates(t, storage, instanceID)
	if len(states) != 1 {
		t.Fatalf("node states = %#v", states)
	}
	if cost := states[0].FinishedAt.Sub(*states[0].StartedAt); cost >= delay {
		t.Fatalf("node duration = %s, should not include the %s state write", cost, delay)
	}
	inst := instanceState(t, storage, instanceID)
	if cost := inst.FinishedAt.Sub(inst.CreatedAt); cost < delay {
		t.Fatalf("instance duration = %s, want wall time including state writes", cost)
	}
}

func TestStateRecordsUnserializableData(t *testing.T) {
	storage := memory.NewStateStorage()
	engine, _ := newStateEngine(t, chainOf([]glowflow.NodeDefinition{nodeDef("a", stateNodeType, nil)}), glowflow.WithStateStorage(storage))

	instanceID, err := engine.Dispatch(context.Background(), "state-flow", map[string]any{"ch": make(chan int)})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	inst := instanceState(t, storage, instanceID)
	input, ok := inst.Input.(map[string]any)
	if !ok || input["_error"] == nil || inst.Status != glowflow.InstanceStatusCompleted {
		t.Fatalf("instance input = %#v, status %s, want error placeholder", inst.Input, inst.Status)
	}
	states := nodeStates(t, storage, instanceID)
	if len(states) != 1 || states[0].Status != glowflow.NodeStatusCompleted || states[0].Input.(map[string]any)["_error"] == nil {
		t.Fatalf("node states = %#v, want completed with error placeholder", states)
	}
}
