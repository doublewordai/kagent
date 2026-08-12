package taskstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	a2a "github.com/a2aproject/a2a-go/v2/a2a"
	a2apb "github.com/a2aproject/a2a-go/v2/a2apb/v1"
	"github.com/a2aproject/a2a-go/v2/a2apb/v1/pbconv"
	a2ataskstore "github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"
	_ "github.com/glebarez/go-sqlite"
	"google.golang.org/protobuf/proto"
)

const localTaskSchema = `CREATE TABLE IF NOT EXISTS a2a_tasks (
	id TEXT PRIMARY KEY,
	task BLOB NOT NULL,
	version INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
)`

// LocalTaskStore persists A2A tasks in a SQLite database on the actor's DurableDir.
type LocalTaskStore struct {
	db *sql.DB
}

var _ a2ataskstore.Store = (*LocalTaskStore)(nil)

// NewLocalTaskStore opens a SQLite task database such as sqlite:////data/tasks.db.
func NewLocalTaskStore(dbURL string) (*LocalTaskStore, error) {
	path, err := localSQLitePath(dbURL)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open local task DB %q: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(localTaskSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate local task DB %q: %w", path, err)
	}
	return &LocalTaskStore{db: db}, nil
}

func localSQLitePath(dbURL string) (string, error) {
	scheme, rest, ok := strings.Cut(dbURL, ":")
	if !ok || (scheme != "sqlite" && !strings.HasPrefix(scheme, "sqlite+")) {
		return "", fmt.Errorf("unsupported task DB URL %q: expected sqlite[+driver]:////<path>", dbURL)
	}
	path := "/" + strings.TrimLeft(rest, "/")
	if path == "/" {
		return "", fmt.Errorf("task DB URL %q has no path", dbURL)
	}
	return path, nil
}

// Close closes the SQLite database.
func (s *LocalTaskStore) Close() error {
	return s.db.Close()
}

func encodeTask(task *a2a.Task) ([]byte, error) {
	if task == nil || task.ID == "" {
		return nil, fmt.Errorf("task and task ID are required")
	}
	pbTask, err := pbconv.ToProtoTask(task)
	if err != nil {
		return nil, fmt.Errorf("encode task: %w", err)
	}
	encoded, err := proto.Marshal(pbTask)
	if err != nil {
		return nil, fmt.Errorf("marshal task: %w", err)
	}
	return encoded, nil
}

func decodeTask(encoded []byte) (*a2a.Task, error) {
	pbTask := &a2apb.Task{}
	if err := proto.Unmarshal(encoded, pbTask); err != nil {
		return nil, fmt.Errorf("unmarshal task: %w", err)
	}
	task, err := pbconv.FromProtoTask(pbTask)
	if err != nil {
		return nil, fmt.Errorf("decode task: %w", err)
	}
	return task, nil
}

// Create implements taskstore.Store.
func (s *LocalTaskStore) Create(ctx context.Context, task *a2a.Task) (a2ataskstore.TaskVersion, error) {
	encoded, err := encodeTask(task)
	if err != nil {
		return a2ataskstore.TaskVersionMissing, err
	}
	result, err := s.db.ExecContext(ctx,
		"INSERT INTO a2a_tasks(id, task, version, updated_at) VALUES (?, ?, 1, ?) ON CONFLICT(id) DO NOTHING",
		task.ID, encoded, time.Now().UnixNano())
	if err != nil {
		return a2ataskstore.TaskVersionMissing, fmt.Errorf("create task %q: %w", task.ID, err)
	}
	created, err := result.RowsAffected()
	if err != nil {
		return a2ataskstore.TaskVersionMissing, fmt.Errorf("check task %q creation: %w", task.ID, err)
	}
	if created == 0 {
		return a2ataskstore.TaskVersionMissing, a2ataskstore.ErrTaskAlreadyExists
	}
	return 1, nil
}

// Update implements taskstore.Store.
func (s *LocalTaskStore) Update(ctx context.Context, req *a2ataskstore.UpdateRequest) (a2ataskstore.TaskVersion, error) {
	if req == nil {
		return a2ataskstore.TaskVersionMissing, fmt.Errorf("update request is required")
	}
	encoded, err := encodeTask(req.Task)
	if err != nil {
		return a2ataskstore.TaskVersionMissing, err
	}
	updatedAt := time.Now().UnixNano()
	var row *sql.Row
	if req.PrevVersion != a2ataskstore.TaskVersionMissing {
		row = s.db.QueryRowContext(ctx,
			"UPDATE a2a_tasks SET task = ?, version = version + 1, updated_at = ? WHERE id = ? AND version = ? RETURNING version",
			encoded, updatedAt, req.Task.ID, req.PrevVersion)
	} else {
		row = s.db.QueryRowContext(ctx,
			"UPDATE a2a_tasks SET task = ?, version = version + 1, updated_at = ? WHERE id = ? RETURNING version",
			encoded, updatedAt, req.Task.ID)
	}
	var version int64
	err = row.Scan(&version)
	if err == nil {
		return a2ataskstore.TaskVersion(version), nil
	}
	if err != sql.ErrNoRows {
		return a2ataskstore.TaskVersionMissing, fmt.Errorf("update task %q: %w", req.Task.ID, err)
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM a2a_tasks WHERE id = ?)", req.Task.ID).Scan(&exists); err != nil {
		return a2ataskstore.TaskVersionMissing, fmt.Errorf("check task %q existence: %w", req.Task.ID, err)
	}
	if exists {
		return a2ataskstore.TaskVersionMissing, a2ataskstore.ErrConcurrentModification
	}
	return a2ataskstore.TaskVersionMissing, a2a.ErrTaskNotFound
}

// Get implements taskstore.Store.
func (s *LocalTaskStore) Get(ctx context.Context, taskID a2a.TaskID) (*a2ataskstore.StoredTask, error) {
	var encoded []byte
	var version int64
	if err := s.db.QueryRowContext(ctx, "SELECT task, version FROM a2a_tasks WHERE id = ?", taskID).Scan(&encoded, &version); err != nil {
		if err == sql.ErrNoRows {
			return nil, a2a.ErrTaskNotFound
		}
		return nil, fmt.Errorf("get task %q: %w", taskID, err)
	}
	task, err := decodeTask(encoded)
	if err != nil {
		return nil, fmt.Errorf("get task %q: %w", taskID, err)
	}
	return &a2ataskstore.StoredTask{Task: task, Version: a2ataskstore.TaskVersion(version)}, nil
}

// List implements taskstore.Store.
func (s *LocalTaskStore) List(ctx context.Context, req *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("list request is required: %w", a2a.ErrInvalidRequest)
	}
	var updatedAt time.Time
	memory := a2ataskstore.NewInMemory(&a2ataskstore.InMemoryStoreConfig{
		Authenticator: func(context.Context) (string, error) { return "local", nil },
		TimeProvider:  func() time.Time { return updatedAt },
	})
	rows, err := s.db.QueryContext(ctx, "SELECT task, updated_at FROM a2a_tasks ORDER BY updated_at DESC, id DESC")
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var encoded []byte
		var updatedAtNanos int64
		if err := rows.Scan(&encoded, &updatedAtNanos); err != nil {
			return nil, fmt.Errorf("scan task: %w", err)
		}
		task, err := decodeTask(encoded)
		if err != nil {
			return nil, err
		}
		updatedAt = time.Unix(0, updatedAtNanos)
		if _, err := memory.Create(ctx, task); err != nil {
			return nil, fmt.Errorf("load task %q for listing: %w", task.ID, err)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	return memory.List(ctx, req)
}
