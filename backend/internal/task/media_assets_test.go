package task

import (
	"errors"
	"testing"

	"yingce/backend/internal/model"
)

func TestMediaTaskProjectResolvesAndRejectsMissing(t *testing.T) {
	repo, db := taskTestRepo(t)
	if err := db.Create(&model.Project{ID: "project-1", UserID: "user-1", Name: "p", Status: model.ProjectStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if id, err := MediaTaskProject(repo, &model.Task{UserID: "user-1", ProjectID: "project-1"}); err != nil || id != "project-1" {
		t.Fatalf("project resolve = %q %v", id, err)
	}
	_, err := MediaTaskProject(repo, &model.Task{UserID: "user-1", ProjectID: "missing"})
	var life *LifecycleError
	if !errors.As(err, &life) || life.Status != 404 {
		t.Fatalf("missing project = %v", err)
	}
	if err := db.Create(&model.Project{ID: "archived", UserID: "user-1", Name: "a", Status: model.ProjectStatusArchived}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := MediaTaskProject(repo, &model.Task{UserID: "user-1", ProjectID: "archived"}); !errors.As(err, &life) || life.Status != 400 {
		t.Fatalf("archived project = %v", err)
	}
}

func TestAudioOutputDurationUsesMeasuredResource(t *testing.T) {
	repo, db := taskTestRepo(t)
	if err := db.Create(&model.Resource{ID: "res-1", UserID: "user-1", Status: model.ResourceStatusReady, DurationMs: 1234}).Error; err != nil {
		t.Fatal(err)
	}
	value := model.Task{UserID: "user-1", Type: "canvas_audio", ResultJSON: `{"url":"resource:res-1"}`}
	if duration, err := AudioOutputDuration(repo, value); err != nil || duration != 1234 {
		t.Fatalf("audio duration = %d %v", duration, err)
	}
	if duration, err := AudioOutputDuration(repo, model.Task{UserID: "user-1", Type: "canvas_image"}); err != nil || duration != 0 {
		t.Fatalf("non-audio duration = %d %v", duration, err)
	}
}
