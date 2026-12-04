package app

// 步骤链版本令牌已整体退役：读账本（cloud_agent_read_ledger.go）负责"读时记账、写时对账"，
// 写落库由 revision CAS 串行化。原先的 Capture/Rewrite/Refresh 版本令牌链已删除。
// 上游调用点（dispatch.go:44、pi_tool_batch.go:178-179）由 server agent 在同窗口清理。
