package app

import (
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	taskmod "yingce/backend/internal/task"
)

// cloudAgentTaskDiagnostic 的合同与投影已归 task 模块；app 只保留入口名，
// 确保 canvas reads、task_get 与上下文快照继续共用同一份 typed 事实。
func cloudAgentTaskDiagnostic(repo *repository.Repository, task *model.Task) map[string]any {
	return taskmod.Diagnostic(repo, task)
}

func cloudAgentTaskSubmissionOutcome(task *model.Task) string {
	return taskmod.SubmissionOutcome(task)
}
