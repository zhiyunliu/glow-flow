package redis

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	redis "github.com/redis/go-redis/v9"
	glowflow "github.com/zhiyunliu/glow-flow"
)

// 键结构：
//   - glowflow:state:instance:{instanceID}  实例状态(string)
//   - glowflow:state:instances               实例ID索引(set)
//   - glowflow:state:nodes:{instanceID}      实例的节点执行记录(hash，field 为执行序号)
//   - glowflow:state:node-instances          有节点执行记录的实例ID索引(set)，用于不指定实例的查询
const (
	redisInstanceIndexKey = "glowflow:state:instances"
	redisNodeIndexKey     = "glowflow:state:node-instances"
)

//go:embed save_instance_state.lua
var redisSaveInstanceLua string

//go:embed delete_instance_state.lua
var redisDeleteInstanceLua string

//go:embed save_node_state.lua
var redisSaveNodeLua string

var (
	redisSaveInstanceScript   = redis.NewScript(redisSaveInstanceLua)
	redisDeleteInstanceScript = redis.NewScript(redisDeleteInstanceLua)
	redisSaveNodeScript       = redis.NewScript(redisSaveNodeLua)
)

type redisStorage struct {
	redis *redis.Client
}

func NewRedisStorage(client *redis.Client) glowflow.StateStorage {
	return &redisStorage{redis: client}
}

func (s *redisStorage) SaveInstanceState(ctx context.Context, state glowflow.InstanceState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	key := s.instanceStateKey(state.InstanceID)
	_, err = s.runRedisScript(ctx, redisSaveInstanceScript, []string{key, redisInstanceIndexKey}, data, state.InstanceID)
	return err
}

func (s *redisStorage) GetInstanceState(ctx context.Context, instanceID string) (glowflow.InstanceState, error) {
	data, err := s.redis.Get(ctx, s.instanceStateKey(instanceID)).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return glowflow.InstanceState{}, fmt.Errorf("instance state %q: %w", instanceID, glowflow.ErrStateNotFound)
		}
		return glowflow.InstanceState{}, err
	}

	var state glowflow.InstanceState
	if err := json.Unmarshal(data, &state); err != nil {
		return glowflow.InstanceState{}, err
	}
	return state, nil
}

func (s *redisStorage) ListInstanceStates(ctx context.Context, filter glowflow.InstanceStateFilter) ([]glowflow.InstanceState, error) {
	ids, err := s.redis.SMembers(ctx, redisInstanceIndexKey).Result()
	if err != nil {
		return nil, err
	}
	sort.Strings(ids)

	statuses := s.instanceStatusSet(filter.Statuses)
	states := make([]glowflow.InstanceState, 0, len(ids))
	for _, id := range ids {
		state, err := s.GetInstanceState(ctx, id)
		if err != nil {
			if errors.Is(err, glowflow.ErrStateNotFound) {
				continue
			}
			return nil, err
		}
		if filter.ChainID != "" && state.ChainID != filter.ChainID {
			continue
		}
		if filter.Version != "" && state.Version != filter.Version {
			continue
		}
		if len(statuses) > 0 && !statuses[state.Status] {
			continue
		}
		states = append(states, state)
	}
	return s.paginateInstances(states, filter.Offset, filter.Limit), nil
}

// DeleteInstanceState 删除实例状态及其节点执行记录
func (s *redisStorage) DeleteInstanceState(ctx context.Context, instanceID string) error {
	keys := []string{s.instanceStateKey(instanceID), redisInstanceIndexKey, s.nodeStatesKey(instanceID), redisNodeIndexKey}
	_, err := s.runRedisScript(ctx, redisDeleteInstanceScript, keys, instanceID)
	return err
}

func (s *redisStorage) SaveNodeState(ctx context.Context, state glowflow.NodeState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	keys := []string{s.nodeStatesKey(state.InstanceID), redisNodeIndexKey}
	_, err = s.runRedisScript(ctx, redisSaveNodeScript, keys, strconv.FormatInt(state.Seq, 10), data, state.InstanceID)
	return err
}

func (s *redisStorage) GetNodeState(ctx context.Context, instanceID string, seq int64) (glowflow.NodeState, error) {
	data, err := s.redis.HGet(ctx, s.nodeStatesKey(instanceID), strconv.FormatInt(seq, 10)).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return glowflow.NodeState{}, fmt.Errorf("node state %q/%d: %w", instanceID, seq, glowflow.ErrStateNotFound)
		}
		return glowflow.NodeState{}, err
	}

	var state glowflow.NodeState
	if err := json.Unmarshal(data, &state); err != nil {
		return glowflow.NodeState{}, err
	}
	return state, nil
}

// ListNodeStates 指定实例ID时只读取该实例的记录；未指定时遍历所有实例，仅适合排查使用
func (s *redisStorage) ListNodeStates(ctx context.Context, filter glowflow.NodeStateFilter) ([]glowflow.NodeState, error) {
	instanceIDs := []string{filter.InstanceID}
	if filter.InstanceID == "" {
		ids, err := s.redis.SMembers(ctx, redisNodeIndexKey).Result()
		if err != nil {
			return nil, err
		}
		instanceIDs = ids
	}

	statuses := s.nodeStatusSet(filter.Statuses)
	states := make([]glowflow.NodeState, 0)
	for _, instanceID := range instanceIDs {
		values, err := s.redis.HGetAll(ctx, s.nodeStatesKey(instanceID)).Result()
		if err != nil {
			return nil, err
		}
		for _, value := range values {
			var state glowflow.NodeState
			if err := json.Unmarshal([]byte(value), &state); err != nil {
				return nil, err
			}
			if filter.ChainID != "" && state.ChainID != filter.ChainID {
				continue
			}
			if filter.NodeID != "" && !strings.Contains(state.NodeID, filter.NodeID) {
				continue
			}
			if len(statuses) > 0 && !statuses[state.Status] {
				continue
			}
			states = append(states, state)
		}
	}
	sort.Slice(states, func(i int, j int) bool {
		if states[i].InstanceID != states[j].InstanceID {
			return states[i].InstanceID < states[j].InstanceID
		}
		return states[i].Seq < states[j].Seq
	})
	return s.paginateNodes(states, filter.Offset, filter.Limit), nil
}

func (s *redisStorage) runRedisScript(ctx context.Context, script *redis.Script, keys []string, args ...any) (any, error) {
	cmd := script.EvalSha(ctx, s.redis, keys, args...)
	if !redis.HasErrorPrefix(cmd.Err(), "NOSCRIPT") {
		return cmd.Result()
	}
	if err := script.Load(ctx, s.redis).Err(); err != nil {
		return nil, err
	}
	return script.EvalSha(ctx, s.redis, keys, args...).Result()
}

func (s *redisStorage) instanceStateKey(instanceID string) string {
	return "glowflow:state:instance:" + instanceID
}

func (s *redisStorage) nodeStatesKey(instanceID string) string {
	return "glowflow:state:nodes:" + instanceID
}

func (s *redisStorage) instanceStatusSet(statuses []glowflow.InstanceStatus) map[glowflow.InstanceStatus]bool {
	set := make(map[glowflow.InstanceStatus]bool, len(statuses))
	for _, status := range statuses {
		set[status] = true
	}
	return set
}

func (s *redisStorage) nodeStatusSet(statuses []glowflow.NodeStatus) map[glowflow.NodeStatus]bool {
	set := make(map[glowflow.NodeStatus]bool, len(statuses))
	for _, status := range statuses {
		set[status] = true
	}
	return set
}

func (s *redisStorage) paginateInstances(states []glowflow.InstanceState, offset int, limit int) []glowflow.InstanceState {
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

func (s *redisStorage) paginateNodes(states []glowflow.NodeState, offset int, limit int) []glowflow.NodeState {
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
