package glowflow

import "time"

type options struct {
	dataRepository    DataRepository
	stateStorage      StateStorage
	stateLevel        StateLevel
	stateStrict       bool
	stateWriteTimeout time.Duration
	registry          NodeRegistry
	compiler          ChainCompiler
	dispatcher        Dispatcher
}

// Option is a function that configures the engine.
type Option func(*options)

// WithDataRepository sets the data repository for the engine.
func WithDataRepository(repo DataRepository) Option {
	return func(o *options) {
		o.dataRepository = repo
	}
}

// WithStateStorage sets the state storage for the engine.
// 未设置(nil)时不记录执行状态。
func WithStateStorage(storage StateStorage) Option {
	return func(o *options) {
		o.stateStorage = storage
	}
}

// WithStateLevel 设置执行状态记录级别，默认 StateLevelNode；
// 流程可通过 metadata.extparams.state_level 覆盖。无效的级别按 StateLevelNode 处理。
func WithStateLevel(level StateLevel) Option {
	return func(o *options) {
		o.stateLevel = level
	}
}

// WithStateStrict 严格模式，默认关闭(状态写入失败只记录日志)。开启后：
//   - 实例开始状态写入失败时 Dispatch 返回错误，不执行流程
//   - 节点开始状态写入失败时不执行该节点，按节点执行失败结束所在分支
//   - 节点执行结果写入失败时，所在分支以该错误结束
func WithStateStrict(strict bool) Option {
	return func(o *options) {
		o.stateStrict = strict
	}
}

// WithStateWriteTimeout 单次状态写入超时，默认 5s。写入不受流程上下文取消的影响。
func WithStateWriteTimeout(timeout time.Duration) Option {
	return func(o *options) {
		if timeout > 0 {
			o.stateWriteTimeout = timeout
		}
	}
}

func WithRegistry(registry NodeRegistry) Option {
	return func(o *options) {
		o.registry = registry
	}
}

func WithChainCompiler(compiler ChainCompiler) Option {
	return func(o *options) {
		o.compiler = compiler
	}
}

func WithDispatcher(dispatcher Dispatcher) Option {
	return func(o *options) {
		o.dispatcher = dispatcher
	}
}
