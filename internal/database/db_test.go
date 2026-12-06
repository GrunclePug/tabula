package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "tabula.db")
	db, err := New(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("New(%q): %v", dbPath, err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("db.Close(): %v", err)
		}
	})
	return db
}

func TestNewSplitPoolsAndPragmas(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	if got := db.write.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("write MaxOpenConnections = %d, want 1", got)
	}
	if got := db.read.Stats().MaxOpenConnections; got != 4 {
		t.Fatalf("read MaxOpenConnections = %d, want 4", got)
	}

	var journalMode string
	if err := db.write.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if strings.ToLower(journalMode) != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var busyTimeout int
	if err := db.write.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatalf("query write busy_timeout: %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("write busy_timeout = %d, want 5000", busyTimeout)
	}

	var readBusyTimeout int
	if err := db.read.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&readBusyTimeout); err != nil {
		t.Fatalf("query read busy_timeout: %v", err)
	}
	if readBusyTimeout != 5000 {
		t.Fatalf("read busy_timeout = %d, want 5000", readBusyTimeout)
	}

	var synchronous int
	if err := db.write.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatalf("query synchronous: %v", err)
	}
	if synchronous != 1 { // NORMAL
		t.Fatalf("synchronous = %d, want 1 (NORMAL)", synchronous)
	}

	var foreignKeys int
	if err := db.write.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}

	var userVersion int
	if err := db.write.QueryRowContext(ctx, "PRAGMA user_version").Scan(&userVersion); err != nil {
		t.Fatalf("query user_version: %v", err)
	}
	if userVersion != 1 {
		t.Fatalf("user_version = %d, want 1", userVersion)
	}

	// Verify read pool enforces mode=ro.
	if _, err := db.read.ExecContext(ctx, "INSERT INTO groups (name) VALUES ('readonly-fail')"); err == nil {
		t.Fatal("expected write on read-only pool to fail, got nil")
	}
}

func TestNewPathWithSpecialCharacters(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "dir with spaces#1?query")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	dbPath := filepath.Join(dir, "tabula%20test.db")

	db, err := New(ctx, dbPath)
	if err != nil {
		t.Fatalf("New(%q): %v", dbPath, err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	g, err := db.CreateGroup(ctx, "Special Path Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	got, err := db.GetGroup(ctx, g.ID)
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}
	if got.Name != "Special Path Group" {
		t.Fatalf("group name = %q, want %q", got.Name, "Special Path Group")
	}
}

func TestMigrationsUpgradeLegacyDB(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	raw, err := sql.Open("sqlite", sqliteDSN(dbPath, writeDSNQuery))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	legacySchema := `
	CREATE TABLE groups (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		pos_x INTEGER NOT NULL DEFAULT 0,
		pos_y INTEGER NOT NULL DEFAULT 0,
		width INTEGER NOT NULL DEFAULT 300,
		height INTEGER NOT NULL DEFAULT 200,
		collapsed BOOLEAN NOT NULL DEFAULT 0
	);
	CREATE TABLE nodes (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		group_id INTEGER NOT NULL,
		name TEXT NOT NULL,
		description TEXT,
		service_url TEXT,
		repo_url TEXT,
		health_check BOOLEAN NOT NULL DEFAULT 0,
		docs_path TEXT,
		icon_source TEXT,
		icon_type TEXT,
		FOREIGN KEY(group_id) REFERENCES groups(id) ON DELETE CASCADE
	);
	INSERT INTO groups (id, name) VALUES (1, 'Legacy Group');
	INSERT INTO nodes (id, group_id, name, service_url) VALUES (1, 1, 'Legacy Node', 'https://example.com');
	`
	if _, err := raw.ExecContext(ctx, legacySchema); err != nil {
		_ = raw.Close()
		t.Fatalf("seed legacy schema: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	db, err := New(ctx, dbPath)
	if err != nil {
		t.Fatalf("New on legacy db: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	var ver int
	if err := db.write.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil {
		t.Fatalf("query user_version: %v", err)
	}
	if ver != 1 {
		t.Fatalf("user_version = %d, want 1", ver)
	}

	groups, err := db.GetGroups(ctx)
	if err != nil {
		t.Fatalf("GetGroups: %v", err)
	}
	if len(groups) != 1 || groups[0].Name != "Legacy Group" {
		t.Fatalf("groups = %+v, want 1 Legacy Group", groups)
	}
	if len(groups[0].Nodes) != 1 || groups[0].Nodes[0].Name != "Legacy Node" {
		t.Fatalf("nodes = %+v, want 1 Legacy Node", groups[0].Nodes)
	}
}

func TestMigrationsRejectNewerSchema(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "future.db")

	raw, err := sql.Open("sqlite", sqliteDSN(dbPath, writeDSNQuery))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := raw.ExecContext(ctx, "PRAGMA user_version = 999"); err != nil {
		_ = raw.Close()
		t.Fatalf("set user_version: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	db, err := New(ctx, dbPath)
	if err == nil {
		_ = db.Close()
		t.Fatal("expected New to reject newer schema version, got nil")
	}
}

func TestGroupAndNodeCRUDAndCascade(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	g1, err := db.CreateGroup(ctx, "Infra")
	if err != nil {
		t.Fatalf("CreateGroup g1: %v", err)
	}
	g2, err := db.CreateGroup(ctx, "Media")
	if err != nil {
		t.Fatalf("CreateGroup g2: %v", err)
	}

	if err := db.RenameGroup(ctx, g1.ID, "Infrastructure"); err != nil {
		t.Fatalf("RenameGroup: %v", err)
	}
	if err := db.RenameGroup(ctx, 9999, "Missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("RenameGroup missing err = %v, want sql.ErrNoRows", err)
	}

	toggled, err := db.ToggleGroupCollapse(ctx, g1.ID)
	if err != nil {
		t.Fatalf("ToggleGroupCollapse: %v", err)
	}
	if !toggled.Collapsed || toggled.Name != "Infrastructure" {
		t.Fatalf("toggled = %+v, want collapsed=true name=Infrastructure", toggled)
	}
	if _, err := db.ToggleGroupCollapse(ctx, 9999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("ToggleGroupCollapse missing err = %v, want sql.ErrNoRows", err)
	}

	if err := db.SaveLayout(ctx, []LayoutUpdate{
		{ID: g1.ID, PosX: 40, PosY: 80, Width: 420, Height: 260},
	}); err != nil {
		t.Fatalf("SaveLayout: %v", err)
	}
	loadedG1, err := db.GetGroup(ctx, g1.ID)
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}
	if loadedG1.PosX != 40 || loadedG1.PosY != 80 || loadedG1.Width != 420 || loadedG1.Height != 260 {
		t.Fatalf("layout = %+v, want (40,80,420,260)", loadedG1)
	}

	n1, err := db.CreateNode(ctx, Node{
		GroupID:     g1.ID,
		Name:        "Grafana",
		ServiceURL:  "https://grafana.example.com",
		Description: "Metrics",
		IconSource:  "/uploads/abc.png",
		IconType:    "url",
		HealthCheck: true,
	})
	if err != nil {
		t.Fatalf("CreateNode n1: %v", err)
	}
	n2, err := db.CreateNode(ctx, Node{
		GroupID:    g1.ID,
		Name:       "Prometheus",
		ServiceURL: "https://prom.example.com",
		IconSource: "https://example.com/icon.png",
		IconType:   "url",
	})
	if err != nil {
		t.Fatalf("CreateNode n2: %v", err)
	}

	icons, err := db.ActiveUploadIcons(ctx)
	if err != nil {
		t.Fatalf("ActiveUploadIcons: %v", err)
	}
	if len(icons) != 1 {
		t.Fatalf("icons = %v, want 1 item", icons)
	}
	if _, ok := icons["abc.png"]; !ok {
		t.Fatalf("expected abc.png in active icons, got %v", icons)
	}

	n1.Name = "Grafana Main"
	n1.Description = "Dashboards"
	updatedN1, err := db.UpdateNode(ctx, n1)
	if err != nil {
		t.Fatalf("UpdateNode: %v", err)
	}
	if updatedN1.Name != "Grafana Main" || updatedN1.Description != "Dashboards" {
		t.Fatalf("updated node = %+v", updatedN1)
	}
	if _, err := db.UpdateNode(ctx, Node{ID: 9999, Name: "Missing"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateNode missing err = %v, want sql.ErrNoRows", err)
	}

	// Reorder n2 before n1 and move n1 to g2.
	if err := db.ReorderNodes(ctx, []NodeReorderUpdate{
		{ID: n2.ID, GroupID: g1.ID},
		{ID: n1.ID, GroupID: g2.ID},
	}); err != nil {
		t.Fatalf("ReorderNodes: %v", err)
	}

	g1Nodes, err := db.GetNodesForGroup(ctx, g1.ID)
	if err != nil {
		t.Fatalf("GetNodesForGroup g1: %v", err)
	}
	if len(g1Nodes) != 1 || g1Nodes[0].ID != n2.ID {
		t.Fatalf("g1Nodes = %+v, want only n2", g1Nodes)
	}

	g2Nodes, err := db.GetNodesForGroup(ctx, g2.ID)
	if err != nil {
		t.Fatalf("GetNodesForGroup g2: %v", err)
	}
	if len(g2Nodes) != 1 || g2Nodes[0].ID != n1.ID {
		t.Fatalf("g2Nodes = %+v, want only n1", g2Nodes)
	}

	// Deleting g2 cascades to n1 via foreign_keys(ON).
	if err := db.DeleteGroup(ctx, g2.ID); err != nil {
		t.Fatalf("DeleteGroup g2: %v", err)
	}
	if _, err := db.GetNode(ctx, n1.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected n1 to be cascade-deleted, got err=%v", err)
	}

	if err := db.DeleteNode(ctx, n2.ID); err != nil {
		t.Fatalf("DeleteNode n2: %v", err)
	}
	if _, err := db.GetNode(ctx, n2.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected n2 to be deleted, got err=%v", err)
	}
}

func TestConcurrentReadsAndWrites(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	baseGroup, err := db.CreateGroup(ctx, "Concurrent")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}

	const (
		writers = 4
		readers = 4
		iters   = 25
	)

	var wg sync.WaitGroup
	errCh := make(chan error, (writers+readers)*iters)

	for w := range writers {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range iters {
				if _, err := db.CreateNode(ctx, Node{
					GroupID:    baseGroup.ID,
					Name:       fmt.Sprintf("svc-%d-%d", worker, i),
					ServiceURL: "https://example.com",
					IconType:   "url",
				}); err != nil {
					errCh <- fmt.Errorf("writer %d iter %d: %w", worker, i, err)
					return
				}
			}
		}(w)
	}

	for r := range readers {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range iters {
				if _, err := db.GetGroups(ctx); err != nil {
					errCh <- fmt.Errorf("reader %d GetGroups iter %d: %w", worker, i, err)
					return
				}
				if _, err := db.ActiveUploadIcons(ctx); err != nil {
					errCh <- fmt.Errorf("reader %d ActiveUploadIcons iter %d: %w", worker, i, err)
					return
				}
			}
		}(r)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}

	nodes, err := db.GetNodesForGroup(ctx, baseGroup.ID)
	if err != nil {
		t.Fatalf("GetNodesForGroup: %v", err)
	}
	if len(nodes) != writers*iters {
		t.Fatalf("node count = %d, want %d", len(nodes), writers*iters)
	}
}
