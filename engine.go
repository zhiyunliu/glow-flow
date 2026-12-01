package glowflow

import (
	"context"
	"fmt"

	cmap "github.com/orcaman/concurrent-map/v2"
)

type Engine struct {
	options *options
	chains  cmap.ConcurrentMap[string, *chainSeries]
}

type chainSeries struct {
	versions      map[string]*chainRuntime
	latestVersion string
	paused        bool
}

type chainRuntime struct {
	definition ChainDefinition
	compiled   *CompiledChain
	stateLevel StateLevel // 流程定义覆盖的记录级别，为空时使用引擎设置
}

// NewEngine creates a new engine with the given options.
func NewEngine(opts ...Option) *Engine {
	engine := &Engine{
		options: &options{
			dataRepository:    DefaultRepository,
			stateStorage:      DefaultStateStorage,
			stateLevel:        StateLevelNode,
			stateWriteTimeout: defaultStateWriteTimeout,
			registry:          DefaultRegistry,
			compiler:          DefaultChainCompiler,
			dispatcher:        DefaultDispatcher,
		},
		chains: cmap.New[*chainSeries](),
	}
	for _, opt := range opts {
		opt(engine.options)
	}
	return engine
}

func (e *Engine) Load(defs ...ChainDefinition) error {
	for _, def := range defs {
		if err := e.loadLocked(def); err != nil {
			return err
		}
	}
	return nil
}

// Run runs the engine.
func (e *Engine) Run() error {
	return nil
}

// Dispatch 执行流程最新版本并等待执行结束，返回实例ID及首个节点执行错误。
// 流程已开始执行时，出错也返回实例ID(可按实例ID查询执行状态)。
// 配置了状态存储时，按记录级别写入实例状态及每次节点执行的记录。
func (e *Engine) Dispatch(ctx context.Context, chainID string, data any) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("context is nil")
	}
	series, ok := e.chains.Get(chainID)
	if !ok {
		return "", fmt.Errorf("flow not loaded: %s", chainID)
	}
	if series.paused {
		return "", fmt.Errorf("flow paused: %s", chainID)
	}
	version := series.latestVersion
	flow, ok := series.versions[version]
	if !ok {
		return "", fmt.Errorf("flow version not loaded: %s@%s", chainID, version)
	}

	instanceID, err := newInstanceID()
	if err != nil {
		return "", err
	}
	msg := NewMessage(instanceID, data)

	rec := e.newRecorder(flow, instanceID)
	if rec != nil {
		ctx = withRecorder(ctx, rec)
	}
	flowCtx := NewContext(ctx, instanceID)
	if err := rec.start(flowCtx, data); err != nil {
		return instanceID, err
	}
	err = e.options.dispatcher.Dispatch(flowCtx, flow.compiled, msg)
	rec.finish(flowCtx, err)
	return instanceID, err
}

// newRecorder 创建实例的状态记录器；未配置状态存储或记录级别为 none 时返回 nil
func (e *Engine) newRecorder(flow *chainRuntime, instanceID string) *instanceRecorder {
	if e.options.stateStorage == nil {
		return nil
	}
	level := flow.stateLevel
	if level == "" {
		level = e.options.stateLevel
	}
	if _, err := ParseStateLevel(string(level)); err != nil {
		level = StateLevelNode
	}
	if level == StateLevelNone {
		return nil
	}
	return &instanceRecorder{
		storage: e.options.stateStorage,
		level:   level,
		strict:  e.options.stateStrict,
		timeout: e.options.stateWriteTimeout,
		state: InstanceState{
			InstanceID: instanceID,
			ChainID:    flow.definition.ID,
			Version:    flow.definition.Version,
		},
	}
}

// Stop stops the engine.
func (e *Engine) Stop() error {
	return nil
}

func (e *Engine) Pause(chainID string) error {

	flow, ok := e.chains.Get(chainID)
	if !ok {
		return fmt.Errorf("chain not loaded: %s", chainID)
	}
	flow.paused = true
	return nil
}

func (e *Engine) Resume(chainID string) error {
	flow, ok := e.chains.Get(chainID)
	if !ok {
		return fmt.Errorf("chain not loaded: %s", chainID)
	}
	flow.paused = false
	return nil
}

func (e *Engine) Reload(def ChainDefinition) error {
	return e.loadLocked(def)
}

func (e *Engine) loadLocked(def ChainDefinition) error {
	if def.ID == "" {
		return fmt.Errorf("chain id is empty")
	}
	if def.Version == "" {
		return fmt.Errorf("chain version is empty")
	}
	stateLevel, err := chainStateLevel(def)
	if err != nil {
		return err
	}
	compiled, err := e.options.compiler.Compile(def, e.options.registry)
	if err != nil {
		return err
	}
	series, ok := e.chains.Get(def.ID)
	if !ok {
		series = &chainSeries{versions: make(map[string]*chainRuntime)}
		e.chains.Set(def.ID, series)
	}
	series.versions[def.Version] = &chainRuntime{definition: def, compiled: compiled, stateLevel: stateLevel}
	series.latestVersion = def.Version
	return nil
}
