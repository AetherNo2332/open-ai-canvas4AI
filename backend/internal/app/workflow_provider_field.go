// 工作流字段定义（WorkflowField）的兼容解析。
//
// 字段 JSON 来自管理后台配置和历史数据，写法不统一（字符串/数字/嵌套对象都出现过）；
// UnmarshalJSON 在这里统一容错，下游只面对规范化后的结构。

package app

import (
	"yingce/backend/internal/generation"
)

// WorkflowField 契约与反序列化实现归属 internal/generation；app 保留别名以兼容现有调用点。
type WorkflowField = generation.WorkflowField
