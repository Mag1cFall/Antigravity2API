package statedb

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/Mag1cFall/Antigravity2API/internal/api"
)

// TestLegacyV0112UpgradePreservesParentChain 验证 v0.1.12 不含 parent 列的旧状态库升级打开后，Responses 与 Interactions 两个作用域的 A→B 父链完整且正文按需读取
func TestLegacyV0112UpgradePreservesParentChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "states.db")
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	legacySchema := `CREATE TABLE states (
		seq INTEGER PRIMARY KEY AUTOINCREMENT, scope TEXT NOT NULL, id TEXT NOT NULL, data BLOB NOT NULL, UNIQUE (scope, id));`
	if _, err := raw.Exec(legacySchema); err != nil {
		t.Fatal(err)
	}
	insert := func(scope, id, parent string, payloadSize int) {
		body, _ := json.Marshal(map[string]any{
			"ParentID": parent,
			"Payload":  string(bytes.Repeat([]byte("a"), payloadSize)),
		})
		if _, err := raw.Exec(`INSERT INTO states (scope, id, data) VALUES (?, ?, ?)`, scope, id, body); err != nil {
			t.Fatal(err)
		}
	}
	insert("responses", "resp_A", "", 1024)
	insert("responses", "resp_B", "resp_A", 1024)
	insert("interactions", "int_A", "", 1024)
	insert("interactions", "int_B", "int_A", 1024)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	// 首次升级打开：补齐 parent 列，Index 只返回 (ID, ParentID)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	checkScope := func(scope, parentID, childID string) {
		t.Helper()
		store := db.Scope(scope)
		nodes := store.Index()
		if len(nodes) != 2 || nodes[0].ID != parentID || nodes[0].ParentID != "" || nodes[1].ID != childID || nodes[1].ParentID != parentID {
			t.Fatalf("%s index = %+v", scope, nodes)
		}
		data, ok := store.Read(childID)
		if !ok || !bytes.Contains(data, []byte(parentID)) {
			t.Fatalf("%s read %s failed: ok=%v", scope, childID, ok)
		}
	}
	checkScope("responses", "resp_A", "resp_B")
	checkScope("interactions", "int_A", "int_B")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// 二次打开：parent 已全部非空，不再扫描 data 列
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var nullParents int
	if err := db.db.QueryRow(`SELECT COUNT(*) FROM states WHERE parent IS NULL`).Scan(&nullParents); err != nil || nullParents != 0 {
		t.Fatalf("nullParents = %d err=%v", nullParents, err)
	}
	checkScope("responses", "resp_A", "resp_B")
	checkScope("interactions", "int_A", "int_B")
}

// TestSaveAndReadOnDemand 验证新写入节点保存 ParentID、可按需读取并正确删除
func TestSaveAndReadOnDemand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "states.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := db.Scope("responses")
	if err := store.Save([]api.SavedState{
		{ID: "r1", ParentID: "", Data: []byte(`{"ParentID":""}`)},
		{ID: "r2", ParentID: "r1", Data: []byte(`{"ParentID":"r1"}`)},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(nil, []string{"r1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s2 := reopened.Scope("responses")
	nodes := s2.Index()
	if len(nodes) != 1 || nodes[0].ID != "r2" || nodes[0].ParentID != "r1" {
		t.Fatalf("nodes = %+v", nodes)
	}
	if _, ok := s2.Read("r1"); ok {
		t.Fatal("已删除节点 r1 仍可读出")
	}
	if data, ok := s2.Read("r2"); !ok || string(data) != `{"ParentID":"r1"}` {
		t.Fatalf("Read(r2) = %q %v", data, ok)
	}
}
