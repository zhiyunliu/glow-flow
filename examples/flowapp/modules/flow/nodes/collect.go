// Package nodes 样例的自定义节点，通过 glowflow.DefaultRegistry.RegisterCall 注册，
// 流程中以 {"type": "custom", "extparams": {"nodetype": "<名称>"}} 使用。
package nodes

import (
	"encoding/json"

	glowflow "github.com/zhiyunliu/glow-flow"
	"github.com/zhiyunliu/glow-flow/constants/enums/relationtype"
)

// CollectCall 收集流程结果：节点的输出(即收到的消息)作为流程结果，由 /flow/run 从节点执行记录中读取
const CollectCall = "example.collect"

func init() {
	if err := glowflow.DefaultRegistry.RegisterCall(CollectCall, collect); err != nil {
		panic(err)
	}
}

// collect 输出流程结果日志，消息原样传递
func collect(ctx glowflow.Context, msg *glowflow.Message) (glowflow.ExecuteResult, error) {
	var data any
	if msg != nil {
		data = msg.Data
	}
	raw, _ := json.Marshal(data)
	glowflow.GetLogger(ctx).Infof("flow instance %s result: %s", ctx.GetInstanceID(), raw)
	return glowflow.ExecuteResult{RelationType: relationtype.Success, Msg: msg}, nil
}
