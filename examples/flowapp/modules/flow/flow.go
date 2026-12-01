package flow

import (
	"context"
	"time"

	glowflow "github.com/zhiyunliu/glow-flow"
	"github.com/zhiyunliu/glow-flow/examples/flowapp/config"
	"github.com/zhiyunliu/glow-flow/examples/flowapp/constants/subcode"
	"github.com/zhiyunliu/glow-flow/examples/flowapp/models"
	"github.com/zhiyunliu/glow-flow/examples/flowapp/pkg/bizerr"
	"github.com/zhiyunliu/glue/log"
)

// Flower 流程执行：执行流程并返回结果与节点执行轨迹，管理已加载的流程
type Flower interface {
	// Run 同步执行流程，流程全部分支结束(或超时)后返回
	Run(ctx context.Context, chainID string, data any) (models.RunResult, error)
	// List 已加载的流程
	List(ctx context.Context) ([]models.ChainInfo, error)
	// Reload 从仓储重新加载全部流程定义
	Reload(ctx context.Context) (models.ReloadResult, error)
}

type FlowerImpl struct {
	logger log.Logger
}

func NewFlower(logger log.Logger) Flower {
	return &FlowerImpl{logger: logger}
}

func (svc *FlowerImpl) Run(ctx context.Context, chainID string, data any) (models.RunResult, error) {
	result := models.RunResult{ChainID: chainID, Results: []any{}, Trace: []models.TraceEvent{}}
	eng, err := current()
	if err != nil {
		return result, err
	}
	meta, ok := eng.chain(chainID)
	if !ok {
		return result, bizerr.NotFound(subcode.ChainNotFound, "流程不存在或未加载：%s", chainID)
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(config.Sys.RunTimeout)*time.Second)
	defer cancel()
	start := time.Now()
	instanceID, err := eng.engine.Dispatch(runCtx, chainID, data)

	result.InstanceID = instanceID
	result.CostMs = time.Since(start).Milliseconds()
	if err != nil {
		// 执行错误随结果返回，便于结合轨迹定位
		svc.logger.Errorf("run flow %s failed, instance:%s, err:%+v", chainID, instanceID, err)
		result.Error = err.Error()
	}
	if instanceID != "" {
		svc.loadState(ctx, eng, meta, &result)
	}
	return result, nil
}

// loadState 从状态存储读取实例状态与节点执行记录，生成执行轨迹与 example.collect 节点的输出
func (svc *FlowerImpl) loadState(ctx context.Context, eng *flowEngine, meta *chainMeta, result *models.RunResult) {
	inst, err := eng.state.GetInstanceState(ctx, result.InstanceID)
	if err != nil {
		svc.logger.Warnf("get instance state failed, instance:%s, err:%v", result.InstanceID, err)
	} else {
		result.Status = string(inst.Status)
	}
	states, err := eng.state.ListNodeStates(ctx, glowflow.NodeStateFilter{InstanceID: result.InstanceID})
	if err != nil {
		svc.logger.Warnf("list node states failed, instance:%s, err:%v", result.InstanceID, err)
		return
	}
	for _, state := range states {
		node := meta.nodes[state.NodeID]
		event := models.TraceEvent{
			Seq:       state.Seq,
			NodeID:    state.NodeID,
			NodeName:  node.NodeName,
			NodeType:  node.NodeType,
			ParentSeq: state.ParentSeq,
			FromSeqs:  state.FromSeqs,
			Status:    string(state.Status),
			Relations: state.Relations,
			End:       state.End,
			Output:    state.Output,
			Error:     state.Error,
		}
		if state.ParentSeq > 0 {
			callIndex := state.CallIndex
			event.CallIndex = &callIndex
		}
		if state.StartedAt != nil && state.FinishedAt != nil {
			event.CostMs = state.FinishedAt.Sub(*state.StartedAt).Milliseconds()
		}
		result.Trace = append(result.Trace, event)
		if meta.collect[state.NodeID] && state.Status == glowflow.NodeStatusCompleted {
			result.Results = append(result.Results, state.Output)
		}
	}
}

func (svc *FlowerImpl) List(ctx context.Context) ([]models.ChainInfo, error) {
	eng, err := current()
	if err != nil {
		return nil, err
	}
	return eng.list(), nil
}

func (svc *FlowerImpl) Reload(ctx context.Context) (models.ReloadResult, error) {
	eng, err := current()
	if err != nil {
		return models.ReloadResult{}, err
	}
	result, err := eng.reload(ctx)
	if err != nil {
		svc.logger.Errorf("reload flows failed, err:%+v", err)
		return result, err
	}
	for chainID, msg := range result.Failed {
		svc.logger.Errorf("load flow %s failed: %s", chainID, msg)
	}
	return result, nil
}

func current() (*flowEngine, error) {
	if std == nil {
		return nil, bizerr.Unavailable(subcode.EngineNotInit, "流程引擎未初始化")
	}
	return std, nil
}
