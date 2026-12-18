package app

import (
	"context"
	"io/fs"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestNewTaskServiceUsesDomainPublicMessage(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	registry := tasks.NewRegistry()
	registry.Register(tasks.NewHandler(tasks.KindScan, nil, func(context.Context, *ent.Tx, tasks.Job, error) (tasks.Change, error) {
		return 0, nil
	}))
	service := newTaskService(store.Client, registry)
	job := store.Client.Task.Create().SetType(string(tasks.KindScan)).SaveX(t.Context())
	if err := service.Queue().Finish(t.Context(), job.ID, fs.ErrNotExist); err != nil {
		t.Fatal(err)
	}
	record := store.Client.Task.GetX(t.Context(), job.ID)
	if record.Error == nil || *record.Error != "资源不存在" {
		t.Fatalf("task error = %v, want 资源不存在", record.Error)
	}
}
