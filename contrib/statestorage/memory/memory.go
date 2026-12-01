package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	glowflow "github.com/zhiyunliu/glow-flow"
)

// DefaultMaxInstances 内存存储默认最多保存的实例数
const DefaultMaxInstances = 1000

type Option func(*memoryStateStorage)

// WithMaxInstances 最多保存的实例数，超出时按结束先后淘汰已结束(completed/failed/canceled)的实例及其节点执行记录，
// 未结束的实例不淘汰；n<=0 表示不限制。
func WithMaxInstances(n int) Option {
	return func(s *memoryStateStorage) {
		s.maxInstances = n
	}
}

// NewStateStorage 创建内存状态存储，默认最多保存 DefaultMaxInstances 个实例
func NewStateStorage(opts ...Option) glowflow.StateStorage {
	s := &memoryStateStorage{
		maxInstances: DefaultMaxInstances,
		instances:    make(map[string]glowflow.InstanceState),
		nodes:        make(map[string]map[int64]glowflow.NodeState),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

type memoryStateStorage struct {
	mu           sync.RWMutex
	maxInstances int
	instances    map[string]glowflow.InstanceState
	nodes        map[string]map[int64]glowflow.NodeState // 实例ID -> 执行序号 -> 节点执行记录
	finished     []string                                // 按结束先后排列的已结束实例ID，用于淘汰
}

func (s *memoryStateStorage) SaveInstanceState(ctx context.Context, state glowflow.InstanceState) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	prev, existed := s.instances[state.InstanceID]
	s.instances[state.InstanceID] = cloneInstanceState(state)
	if isFinished(state.Status) && !(existed && isFinished(prev.Status)) {
		s.finished = append(s.finished, state.InstanceID)
	}
	s.evictLocked()
	return nil
}

// evictLocked 实例数超出上限时淘汰最早结束的实例
func (s *memoryStateStorage) evictLocked() {
	for s.maxInstances > 0 && len(s.instances) > s.maxInstances && len(s.finished) > 0 {
		id := s.finished[0]
		s.finished = s.finished[1:]
		if state, ok := s.instances[id]; ok && isFinished(state.Status) {
			delete(s.instances, id)
			delete(s.nodes, id)
		}
	}
}

func isFinished(status glowflow.InstanceStatus) bool {
	switch status {
	case glowflow.InstanceStatusCompleted, glowflow.InstanceStatusFailed, glowflow.InstanceStatusCanceled:
		return true
	}
	return false
}

func (s *memoryStateStorage) GetInstanceState(ctx context.Context, instanceID string) (glowflow.InstanceState, error) {
	if err := ctx.Err(); err != nil {
		return glowflow.InstanceState{}, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.instances[instanceID]
	if !ok {
		return glowflow.InstanceState{}, fmt.Errorf("instance state %q: %w", instanceID, glowflow.ErrStateNotFound)
	}
	return cloneInstanceState(state), nil
}

func (s *memoryStateStorage) ListInstanceStates(ctx context.Context, filter glowflow.InstanceStateFilter) ([]glowflow.InstanceState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	ids := make([]string, 0, len(s.instances))
	for id := range s.instances {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	statuses := instanceStatusSet(filter.Statuses)
	states := make([]glowflow.InstanceState, 0, len(ids))
	for _, id := range ids {
		state := s.instances[id]
		if filter.ChainID != "" && state.ChainID != filter.ChainID {
			continue
		}
		if filter.Version != "" && state.Version != filter.Version {
			continue
		}
		if len(statuses) > 0 && !statuses[state.Status] {
			continue
		}
		states = append(states, cloneInstanceState(state))
	}
	return paginateInstances(states, filter.Offset, filter.Limit), nil
}

func (s *memoryStateStorage) DeleteInstanceState(ctx context.Context, instanceID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.instances, instanceID)
	delete(s.nodes, instanceID)
	for i, id := range s.finished {
		if id == instanceID {
			s.finished = append(s.finished[:i], s.finished[i+1:]...)
			break
		}
	}
	return nil
}

func (s *memoryStateStorage) SaveNodeState(ctx context.Context, state glowflow.NodeState) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	nodes := s.nodes[state.InstanceID]
	if nodes == nil {
		nodes = make(map[int64]glowflow.NodeState)
		s.nodes[state.InstanceID] = nodes
	}
	nodes[state.Seq] = cloneNodeState(state)
	return nil
}

func (s *memoryStateStorage) GetNodeState(ctx context.Context, instanceID string, seq int64) (glowflow.NodeState, error) {
	if err := ctx.Err(); err != nil {
		return glowflow.NodeState{}, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.nodes[instanceID][seq]
	if !ok {
		return glowflow.NodeState{}, fmt.Errorf("node state %q/%d: %w", instanceID, seq, glowflow.ErrStateNotFound)
	}
	return cloneNodeState(state), nil
}

func (s *memoryStateStorage) ListNodeStates(ctx context.Context, filter glowflow.NodeStateFilter) ([]glowflow.NodeState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	statuses := nodeStatusSet(filter.Statuses)
	states := make([]glowflow.NodeState, 0)
	for instanceID, nodes := range s.nodes {
		if filter.InstanceID != "" && instanceID != filter.InstanceID {
			continue
		}
		for _, state := range nodes {
			if filter.ChainID != "" && state.ChainID != filter.ChainID {
				continue
			}
			if filter.NodeID != "" && !strings.Contains(state.NodeID, filter.NodeID) {
				continue
			}
			if len(statuses) > 0 && !statuses[state.Status] {
				continue
			}
			states = append(states, cloneNodeState(state))
		}
	}
	sort.Slice(states, func(i int, j int) bool {
		if states[i].InstanceID != states[j].InstanceID {
			return states[i].InstanceID < states[j].InstanceID
		}
		return states[i].Seq < states[j].Seq
	})
	return paginateNodes(states, filter.Offset, filter.Limit), nil
}

func instanceStatusSet(statuses []glowflow.InstanceStatus) map[glowflow.InstanceStatus]bool {
	set := make(map[glowflow.InstanceStatus]bool, len(statuses))
	for _, status := range statuses {
		set[status] = true
	}
	return set
}

func nodeStatusSet(statuses []glowflow.NodeStatus) map[glowflow.NodeStatus]bool {
	set := make(map[glowflow.NodeStatus]bool, len(statuses))
	for _, status := range statuses {
		set[status] = true
	}
	return set
}

func paginateInstances(states []glowflow.InstanceState, offset int, limit int) []glowflow.InstanceState {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(states) {
		return []glowflow.InstanceState{}
	}
	states = states[offset:]
	if limit > 0 && limit < len(states) {
		states = states[:limit]
	}
	return states
}

func paginateNodes(states []glowflow.NodeState, offset int, limit int) []glowflow.NodeState {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(states) {
		return []glowflow.NodeState{}
	}
	states = states[offset:]
	if limit > 0 && limit < len(states) {
		states = states[:limit]
	}
	return states
}

func cloneInstanceState(state glowflow.InstanceState) glowflow.InstanceState {
	state.CurrentNodeIDs = append([]string(nil), state.CurrentNodeIDs...)
	state.Variables = cloneMap(state.Variables)
	state.Input = cloneAny(state.Input)
	if state.FinishedAt != nil {
		finishedAt := *state.FinishedAt
		state.FinishedAt = &finishedAt
	}
	return state
}

func cloneNodeState(state glowflow.NodeState) glowflow.NodeState {
	state.FromSeqs = append([]int64(nil), state.FromSeqs...)
	state.Relations = append([]string(nil), state.Relations...)
	state.Input = cloneAny(state.Input)
	state.Output = cloneAny(state.Output)
	state.Metadata = cloneMap(state.Metadata)
	if state.StartedAt != nil {
		startedAt := *state.StartedAt
		state.StartedAt = &startedAt
	}
	if state.FinishedAt != nil {
		finishedAt := *state.FinishedAt
		state.FinishedAt = &finishedAt
	}
	return state
}

func cloneAny(value any) any {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var cloned any
	if err := json.Unmarshal(data, &cloned); err != nil {
		return value
	}
	return cloned
}

func cloneMap[M ~map[string]any](source M) M {
	if source == nil {
		return nil
	}
	clone := make(M, len(source))
	for key, value := range source {
		clone[key] = cloneAny(value)
	}
	return clone
}
