package flow

import (
	"context"
	"sort"
	"sync"

	glowflow "github.com/zhiyunliu/glow-flow"
	"github.com/zhiyunliu/glow-flow/contrib/repository/jsonfile"
	xdbstate "github.com/zhiyunliu/glow-flow/contrib/statestorage/xdb"
	"github.com/zhiyunliu/glow-flow/examples/flowapp/config"
	"github.com/zhiyunliu/glow-flow/examples/flowapp/models"
	"github.com/zhiyunliu/glow-flow/examples/flowapp/modules/flow/nodes"
	"github.com/zhiyunliu/glue/log"
)

// flowEngine 流程引擎实例：从 jsonfile 仓储(工作目录下的 glowflow/*.json)加载流程定义，
// 执行状态(实例状态及每次节点执行)写入 xdb 状态存储
type flowEngine struct {
	repo   glowflow.DataRepository
	state  glowflow.StateStorage
	engine *glowflow.Engine

	mu     sync.RWMutex
	chains map[string]*chainMeta
}

// chainMeta 已加载流程的信息，用于将节点执行记录转换为执行轨迹
type chainMeta struct {
	info    models.ChainInfo
	nodes   map[string]glowflow.NodeDefinition
	collect map[string]bool // example.collect 节点
}

var std *flowEngine

// Init 服务启动时创建引擎并加载全部流程。
// 仓储读取失败时阻止启动；个别流程编译失败只记录日志，修正后可调用 /flow/reload 重新加载。
func Init(ctx context.Context, logger log.Logger) error {
	repo := jsonfile.NewRepository()
	state := xdbstate.NewStateStorage(config.Sys.StateDB)
	opts := []glowflow.Option{glowflow.WithDataRepository(repo), glowflow.WithStateStorage(state)}
	if config.Sys.StateLevel != "" {
		level, err := glowflow.ParseStateLevel(config.Sys.StateLevel)
		if err != nil {
			return err
		}
		opts = append(opts, glowflow.WithStateLevel(level))
	}
	eng := &flowEngine{
		repo:   repo,
		state:  state,
		engine: glowflow.NewEngine(opts...),
		chains: make(map[string]*chainMeta),
	}
	result, err := eng.reload(ctx)
	if err != nil {
		return err
	}
	for chainID, msg := range result.Failed {
		logger.Errorf("load flow %s failed: %s", chainID, msg)
	}
	logger.Infof("loaded %d flows: %v", len(result.Loaded), result.Loaded)
	std = eng
	return nil
}

// reload 从仓储重新加载全部流程定义
func (e *flowEngine) reload(ctx context.Context) (models.ReloadResult, error) {
	result := models.ReloadResult{Loaded: []string{}}
	defs, err := e.repo.LoadChainDefinitions(ctx)
	if err != nil {
		return result, err
	}
	for _, def := range defs {
		if err := e.engine.Load(*def); err != nil {
			if result.Failed == nil {
				result.Failed = make(map[string]string)
			}
			result.Failed[def.ID] = err.Error()
			continue
		}
		e.mu.Lock()
		e.chains[def.ID] = newChainMeta(def)
		e.mu.Unlock()
		result.Loaded = append(result.Loaded, def.ID)
	}
	sort.Strings(result.Loaded)
	return result, nil
}

func newChainMeta(def *glowflow.ChainDefinition) *chainMeta {
	meta := &chainMeta{
		info:    models.ChainInfo{ID: def.ID, Name: def.Metadata.Name, Version: def.Version, Nodes: len(def.Nodes)},
		nodes:   make(map[string]glowflow.NodeDefinition, len(def.Nodes)),
		collect: make(map[string]bool),
	}
	for _, node := range def.Nodes {
		meta.nodes[node.ID] = node
		if node.NodeType == "custom" && node.ExtParams.GetString("nodetype") == nodes.CollectCall {
			meta.collect[node.ID] = true
		}
	}
	return meta
}

func (e *flowEngine) chain(chainID string) (*chainMeta, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	meta, ok := e.chains[chainID]
	return meta, ok
}

func (e *flowEngine) list() []models.ChainInfo {
	e.mu.RLock()
	defer e.mu.RUnlock()
	list := make([]models.ChainInfo, 0, len(e.chains))
	for _, meta := range e.chains {
		list = append(list, meta.info)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list
}
