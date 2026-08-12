package taskstore

import (
	"path/filepath"
	"testing"

	a2a "github.com/a2aproject/a2a-go/v2/a2a"
	a2ataskstore "github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalTaskStoreDurabilityListAndVersions(t *testing.T) {
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "tasks.db")
	store, err := NewLocalTaskStore(dbURL)
	require.NoError(t, err)

	first := &a2a.Task{
		ID:        "task-1",
		ContextID: "context-1",
		Status:    a2a.TaskStatus{State: a2a.TaskStateWorking},
		History: []*a2a.Message{
			a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("old")),
			a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("new")),
		},
		Artifacts: []*a2a.Artifact{{ID: "artifact-1", Parts: a2a.ContentParts{a2a.NewTextPart("result")}}},
	}
	version, err := store.Create(t.Context(), first)
	require.NoError(t, err)
	assert.Equal(t, a2ataskstore.TaskVersion(1), version)

	first.Status.State = a2a.TaskStateCompleted
	version, err = store.Update(t.Context(), &a2ataskstore.UpdateRequest{Task: first, PrevVersion: version})
	require.NoError(t, err)
	assert.Equal(t, a2ataskstore.TaskVersion(2), version)
	_, err = store.Update(t.Context(), &a2ataskstore.UpdateRequest{Task: first, PrevVersion: 1})
	require.ErrorIs(t, err, a2ataskstore.ErrConcurrentModification)

	_, err = store.Create(t.Context(), &a2a.Task{
		ID:        "task-2",
		ContextID: "context-2",
		Status:    a2a.TaskStatus{State: a2a.TaskStateWorking},
	})
	require.NoError(t, err)
	require.NoError(t, store.Close())

	store, err = NewLocalTaskStore(dbURL)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	stored, err := store.Get(t.Context(), first.ID)
	require.NoError(t, err)
	assert.Equal(t, a2ataskstore.TaskVersion(2), stored.Version)
	assert.Equal(t, a2a.TaskStateCompleted, stored.Task.Status.State)

	historyLength := 1
	listed, err := store.List(t.Context(), &a2a.ListTasksRequest{
		ContextID:        "context-1",
		Status:           a2a.TaskStateCompleted,
		HistoryLength:    &historyLength,
		IncludeArtifacts: true,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, listed.TotalSize)
	require.Len(t, listed.Tasks, 1)
	require.Len(t, listed.Tasks[0].History, 1)
	assert.Equal(t, "new", listed.Tasks[0].History[0].Parts[0].Text())
	require.Len(t, listed.Tasks[0].Artifacts, 1)

	page, err := store.List(t.Context(), &a2a.ListTasksRequest{PageSize: 1})
	require.NoError(t, err)
	assert.Equal(t, 2, page.TotalSize)
	require.Len(t, page.Tasks, 1)
	require.NotEmpty(t, page.NextPageToken)
	nextPage, err := store.List(t.Context(), &a2a.ListTasksRequest{PageSize: 1, PageToken: page.NextPageToken})
	require.NoError(t, err)
	require.Len(t, nextPage.Tasks, 1)
	assert.NotEqual(t, page.Tasks[0].ID, nextPage.Tasks[0].ID)

	_, err = store.Get(t.Context(), "missing")
	require.ErrorIs(t, err, a2a.ErrTaskNotFound)
}
