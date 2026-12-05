package app

import (
	"yingce/backend/internal/canvas/commands"
	tasks "yingce/backend/internal/task/canvasbinding"
)

// CanvasCommandServices lazily enables the durable canvas command/task chain
// used by the web canvas so previs submissions and materialization use one
// permissioned path.
func (s *Service) CanvasCommandServices() (*commands.Service, *tasks.Service) {
	if s.canvasCommands != nil && s.canvasTasks != nil {
		return s.canvasCommands, s.canvasTasks
	}
	s.canvasCommandMode = true
	s.canvasCommands = commands.NewService(s.repo, commands.ServiceOptions{Validation: s.CanvasCommandValidation})
	s.canvasTasks = tasks.NewService(s.repo, s.canvasCommands, s.CanvasTaskSubmitter(), s.CanvasTaskOptions())
	return s.canvasCommands, s.canvasTasks
}
