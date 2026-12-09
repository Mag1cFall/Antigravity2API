// Package statedb 在本地 SQLite 中保存公开 API 的续接节点
package statedb

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Mag1cFall/Antigravity2API/internal/api"
	"github.com/Mag1cFall/Antigravity2API/internal/sqlitedb"
)

const schema = `
CREATE TABLE IF NOT EXISTS states (
 seq INTEGER PRIMARY KEY AUTOINCREMENT, scope TEXT NOT NULL, id TEXT NOT NULL, parent TEXT, data BLOB NOT NULL, UNIQUE (scope, id));`

// DB 是续接状态库
type DB struct {
	db *sql.DB
}

// Open 打开或创建续接状态库，并对旧版尚未写入 parent 列的记录补齐一次续接起点
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sqlitedb.Open(path, schema)
	if err != nil {
		return nil, fmt.Errorf("初始化续接状态库: %w", err)
	}
	if err := backfillParents(db); err != nil {
		return nil, errors.Join(fmt.Errorf("补齐续接状态索引: %w", err), db.Close())
	}
	return &DB{db: db}, nil
}

// backfillParents 把旧版状态库中 parent 为空的节点从正文 JSON 补齐续接起点，仅首次升级时执行
func backfillParents(db *sql.DB) error {
	rows, err := db.Query(`SELECT seq, data FROM states WHERE parent IS NULL`)
	if err != nil {
		return err
	}
	type entry struct {
		seq    int64
		parent string
	}
	var updates []entry
	for rows.Next() {
		var seq int64
		var data []byte
		if err := rows.Scan(&seq, &data); err != nil {
			return errors.Join(err, rows.Close())
		}
		var head struct {
			ParentID string `json:"ParentID"`
		}
		_ = json.Unmarshal(data, &head)
		updates = append(updates, entry{seq: seq, parent: head.ParentID})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(updates) == 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`UPDATE states SET parent = ? WHERE seq = ?`)
	if err != nil {
		return errors.Join(err, tx.Rollback())
	}
	for _, item := range updates {
		if _, err := stmt.Exec(item.parent, item.seq); err != nil {
			return errors.Join(err, stmt.Close(), tx.Rollback())
		}
	}
	if err := stmt.Close(); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// Close 关闭续接状态库
func (d *DB) Close() error {
	return d.db.Close()
}

// Scope 返回 scope 下的续接节点存储，Responses 与 Interactions 各用一个 scope
func (d *DB) Scope(scope string) api.StateStore {
	return &store{db: d.db, scope: scope}
}

// store 是一个 scope 下的续接节点存储
type store struct {
	db    *sql.DB
	scope string
}

// Index 按保存顺序读出全部节点的 ID 与续接起点，不加载节点正文，读取失败时记录日志并返回已读到的索引
func (s *store) Index() []api.StateNode {
	nodes, err := s.index()
	if err != nil {
		slog.Warn("读取续接状态失败 | 错误="+err.Error(), "source", "service")
	}
	return nodes
}

func (s *store) index() ([]api.StateNode, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(parent, '') FROM states WHERE scope = ? ORDER BY seq`, s.scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []api.StateNode
	for rows.Next() {
		var node api.StateNode
		if err := rows.Scan(&node.ID, &node.ParentID); err != nil {
			return nodes, err
		}
		nodes = append(nodes, node)
	}
	return nodes, rows.Err()
}

// Read 按需读出节点正文，节点不存在或读取失败时返回 false
func (s *store) Read(id string) ([]byte, bool) {
	var data []byte
	if err := s.db.QueryRow(`SELECT data FROM states WHERE scope = ? AND id = ?`, s.scope, id).Scan(&data); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("读取续接状态失败 | 错误="+err.Error(), "source", "service")
		}
		return nil, false
	}
	return data, true
}

// Save 在一个事务中写入节点并删除已移除的节点，已有节点保留原保存顺序，失败时记录日志并返回错误
func (s *store) Save(saved []api.SavedState, removed []string) error {
	if err := s.save(saved, removed); err != nil {
		slog.Warn("保存续接状态失败 | 错误="+err.Error(), "source", "service")
		return err
	}
	return nil
}

func (s *store) save(saved []api.SavedState, removed []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, state := range saved {
		if _, err := tx.Exec(`INSERT INTO states (scope, id, parent, data) VALUES (?, ?, ?, ?) ON CONFLICT (scope, id) DO UPDATE SET parent = excluded.parent, data = excluded.data`,
			s.scope, state.ID, state.ParentID, state.Data); err != nil {
			return errors.Join(err, tx.Rollback())
		}
	}
	for _, id := range removed {
		if _, err := tx.Exec(`DELETE FROM states WHERE scope = ? AND id = ?`, s.scope, id); err != nil {
			return errors.Join(err, tx.Rollback())
		}
	}
	return tx.Commit()
}
