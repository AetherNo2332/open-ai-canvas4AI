// Package task 是任务系统的独立 domain 模块。
//
// 迁移按《task-module-independence-assessment》Step 0 → Step 6 推进：先收查询门面，
// 再迁通用生命周期、canvas 绑定适配、generation 端口与 TaskScope。本包不得
// import app/service/handler；canvas/commands 与 generation 也不得反向 import 本包。
package task
