package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

const (
	writeDSNQuery = "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_txlock=immediate"
	readDSNQuery  = "mode=ro&_pragma=busy_timeout(5000)"
)

type DB struct {
	write *sql.DB
	read  *sql.DB
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func sqliteDSN(dbPath, rawQuery string) string {
	u := url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(dbPath),
		RawQuery: rawQuery,
	}
	return u.String()
}

func New(ctx context.Context, dbPath string) (*DB, error) {
	writeDB, err := sql.Open("sqlite", sqliteDSN(dbPath, writeDSNQuery))
	if err != nil {
		return nil, fmt.Errorf("open sqlite write pool: %w", err)
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)

	if err := writeDB.PingContext(ctx); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("ping sqlite write pool: %w", err)
	}

	if err := runMigrations(ctx, writeDB); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	readDB, err := sql.Open("sqlite", sqliteDSN(dbPath, readDSNQuery))
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("open sqlite read pool: %w", err)
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)

	if err := readDB.PingContext(ctx); err != nil {
		_ = readDB.Close()
		_ = writeDB.Close()
		return nil, fmt.Errorf("ping sqlite read pool: %w", err)
	}

	return &DB{
		write: writeDB,
		read:  readDB,
	}, nil
}

func (db *DB) Close() error {
	var readErr, writeErr error
	if db.read != nil {
		readErr = db.read.Close()
	}
	if db.write != nil {
		writeErr = db.write.Close()
	}
	return errors.Join(readErr, writeErr)
}

type migration struct {
	version int
	name    string
	sql     string
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}

	var migs []migration
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			return nil, fmt.Errorf("invalid migration filename %q", entry.Name())
		}
		ver, err := strconv.Atoi(prefix)
		if err != nil || ver <= 0 {
			return nil, fmt.Errorf("invalid migration version in %q", entry.Name())
		}
		body, err := migrationFS.ReadFile(path.Join("migrations", entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", entry.Name(), err)
		}
		migs = append(migs, migration{
			version: ver,
			name:    entry.Name(),
			sql:     string(body),
		})
	}

	slices.SortFunc(migs, func(a, b migration) int {
		return a.version - b.version
	})

	for i := 1; i < len(migs); i++ {
		if migs[i].version == migs[i-1].version {
			return nil, fmt.Errorf("duplicate migration version %d", migs[i].version)
		}
	}

	return migs, nil
}

func runMigrations(ctx context.Context, db *sql.DB) error {
	migs, err := loadMigrations()
	if err != nil {
		return err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migrations tx: %w", err)
	}
	defer tx.Rollback()

	var currentVersion int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&currentVersion); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}

	latestVersion := 0
	if len(migs) > 0 {
		latestVersion = migs[len(migs)-1].version
	}
	if currentVersion > latestVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", currentVersion, latestVersion)
	}

	for _, mig := range migs {
		if mig.version <= currentVersion {
			continue
		}

		if err := applyMigration(ctx, tx, mig); err != nil {
			return fmt.Errorf("apply migration %s: %w", mig.name, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migrations: %w", err)
	}

	return nil
}

func applyMigration(ctx context.Context, tx *sql.Tx, mig migration) error {
	if _, err := tx.ExecContext(ctx, mig.sql); err != nil {
		return err
	}

	// Preserve upgrade path for legacy v0.1.0 databases created before sort_order existed.
	if mig.version == 1 {
		hasSortOrder, err := tableHasColumn(ctx, tx, "nodes", "sort_order")
		if err != nil {
			return err
		}
		if !hasSortOrder {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE nodes ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0"); err != nil {
				return err
			}
		}
	}

	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", mig.version)); err != nil {
		return err
	}
	return nil
}

func tableHasColumn(ctx context.Context, q querier, table, column string) (bool, error) {
	rows, err := q.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return false, nil
}

func (db *DB) GetGroups(ctx context.Context) ([]Group, error) {
	tx, err := db.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin read groups tx: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, "SELECT id, name, pos_x, pos_y, width, height, collapsed FROM groups ORDER BY id ASC")
	if err != nil {
		return nil, fmt.Errorf("query groups: %w", err)
	}

	var groups []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.PosX, &g.PosY, &g.Width, &g.Height, &g.Collapsed); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan group: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate groups: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close groups rows: %w", err)
	}

	for i := range groups {
		nodes, err := getNodesForGroup(ctx, tx, groups[i].ID)
		if err != nil {
			return nil, err
		}
		groups[i].Nodes = nodes
	}

	return groups, nil
}

func (db *DB) GetNodesForGroup(ctx context.Context, groupID int) ([]Node, error) {
	return getNodesForGroup(ctx, db.read, groupID)
}

func getNodesForGroup(ctx context.Context, q querier, groupID int) ([]Node, error) {
	rows, err := q.QueryContext(ctx, "SELECT id, group_id, name, COALESCE(description, ''), COALESCE(service_url, ''), COALESCE(repo_url, ''), health_check, COALESCE(docs_path, ''), COALESCE(icon_source, ''), COALESCE(icon_type, '') FROM nodes WHERE group_id = ? ORDER BY sort_order ASC, id ASC", groupID)
	if err != nil {
		return nil, fmt.Errorf("query nodes for group %d: %w", groupID, err)
	}
	defer rows.Close()

	var nodes []Node
	for rows.Next() {
		var n Node
		if err := rows.Scan(&n.ID, &n.GroupID, &n.Name, &n.Description, &n.ServiceURL, &n.RepoURL, &n.HealthCheck, &n.DocsPath, &n.IconSource, &n.IconType); err != nil {
			return nil, fmt.Errorf("scan node: %w", err)
		}
		nodes = append(nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate nodes for group %d: %w", groupID, err)
	}
	return nodes, nil
}

func (db *DB) CreateGroup(ctx context.Context, name string) (Group, error) {
	res, err := db.write.ExecContext(ctx, "INSERT INTO groups (name, pos_x, pos_y, width, height, collapsed) VALUES (?, ?, ?, ?, ?, ?)", name, 100, 100, 300, 200, 0)
	if err != nil {
		return Group{}, fmt.Errorf("insert group: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Group{}, fmt.Errorf("read created group id: %w", err)
	}
	return Group{
		ID:        int(id),
		Name:      name,
		PosX:      100,
		PosY:      100,
		Width:     300,
		Height:    200,
		Collapsed: false,
		Nodes:     []Node{},
	}, nil
}

func (db *DB) GetGroup(ctx context.Context, id int) (Group, error) {
	tx, err := db.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Group{}, fmt.Errorf("begin read group tx: %w", err)
	}
	defer tx.Rollback()

	return getGroup(ctx, tx, id)
}

func getGroup(ctx context.Context, q querier, id int) (Group, error) {
	var g Group
	err := q.QueryRowContext(ctx, "SELECT id, name, pos_x, pos_y, width, height, collapsed FROM groups WHERE id = ?", id).
		Scan(&g.ID, &g.Name, &g.PosX, &g.PosY, &g.Width, &g.Height, &g.Collapsed)
	if err != nil {
		return Group{}, err
	}
	nodes, err := getNodesForGroup(ctx, q, g.ID)
	if err != nil {
		return Group{}, err
	}
	g.Nodes = nodes
	return g, nil
}

func (db *DB) ToggleGroupCollapse(ctx context.Context, id int) (Group, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, fmt.Errorf("begin toggle collapse tx: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, "UPDATE groups SET collapsed = NOT collapsed WHERE id = ?", id)
	if err != nil {
		return Group{}, fmt.Errorf("toggle group %d collapse: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Group{}, fmt.Errorf("check toggle group %d rows affected: %w", id, err)
	}
	if affected == 0 {
		return Group{}, sql.ErrNoRows
	}

	g, err := getGroup(ctx, tx, id)
	if err != nil {
		return Group{}, err
	}
	if err := tx.Commit(); err != nil {
		return Group{}, fmt.Errorf("commit toggle group %d collapse: %w", id, err)
	}
	return g, nil
}

func (db *DB) DeleteGroup(ctx context.Context, id int) error {
	if _, err := db.write.ExecContext(ctx, "DELETE FROM groups WHERE id = ?", id); err != nil {
		return fmt.Errorf("delete group %d: %w", id, err)
	}
	return nil
}

type LayoutUpdate struct {
	ID     int `json:"id"`
	PosX   int `json:"pos_x"`
	PosY   int `json:"pos_y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (db *DB) SaveLayout(ctx context.Context, updates []LayoutUpdate) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin save layout tx: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, "UPDATE groups SET pos_x = ?, pos_y = ?, width = ?, height = ? WHERE id = ?")
	if err != nil {
		return fmt.Errorf("prepare save layout stmt: %w", err)
	}
	defer stmt.Close()

	for _, u := range updates {
		if _, err := stmt.ExecContext(ctx, u.PosX, u.PosY, u.Width, u.Height, u.ID); err != nil {
			return fmt.Errorf("update group %d layout: %w", u.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit save layout: %w", err)
	}
	return nil
}

func (db *DB) GetNode(ctx context.Context, id int) (Node, error) {
	return getNode(ctx, db.read, id)
}

func getNode(ctx context.Context, q querier, id int) (Node, error) {
	var n Node
	err := q.QueryRowContext(ctx, "SELECT id, group_id, name, COALESCE(description, ''), COALESCE(service_url, ''), COALESCE(repo_url, ''), health_check, COALESCE(docs_path, ''), COALESCE(icon_source, ''), COALESCE(icon_type, '') FROM nodes WHERE id = ?", id).
		Scan(&n.ID, &n.GroupID, &n.Name, &n.Description, &n.ServiceURL, &n.RepoURL, &n.HealthCheck, &n.DocsPath, &n.IconSource, &n.IconType)
	return n, err
}

func (db *DB) CreateNode(ctx context.Context, n Node) (Node, error) {
	res, err := db.write.ExecContext(ctx, "INSERT INTO nodes (group_id, name, description, service_url, repo_url, health_check, docs_path, icon_source, icon_type) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		n.GroupID, n.Name, n.Description, n.ServiceURL, n.RepoURL, n.HealthCheck, n.DocsPath, n.IconSource, n.IconType)
	if err != nil {
		return Node{}, fmt.Errorf("insert node: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Node{}, fmt.Errorf("read created node id: %w", err)
	}
	n.ID = int(id)
	return n, nil
}

func (db *DB) UpdateNode(ctx context.Context, n Node) (Node, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return Node{}, fmt.Errorf("begin update node tx: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, "UPDATE nodes SET name = ?, service_url = ?, description = ?, repo_url = ?, health_check = ?, docs_path = ?, icon_source = ? WHERE id = ?",
		n.Name, n.ServiceURL, n.Description, n.RepoURL, n.HealthCheck, n.DocsPath, n.IconSource, n.ID)
	if err != nil {
		return Node{}, fmt.Errorf("update node %d: %w", n.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Node{}, fmt.Errorf("check update node %d rows affected: %w", n.ID, err)
	}
	if affected == 0 {
		return Node{}, sql.ErrNoRows
	}

	updated, err := getNode(ctx, tx, n.ID)
	if err != nil {
		return Node{}, err
	}
	if err := tx.Commit(); err != nil {
		return Node{}, fmt.Errorf("commit update node %d: %w", n.ID, err)
	}
	return updated, nil
}

func (db *DB) DeleteNode(ctx context.Context, id int) error {
	if _, err := db.write.ExecContext(ctx, "DELETE FROM nodes WHERE id = ?", id); err != nil {
		return fmt.Errorf("delete node %d: %w", id, err)
	}
	return nil
}

func (db *DB) RenameGroup(ctx context.Context, id int, name string) error {
	res, err := db.write.ExecContext(ctx, "UPDATE groups SET name = ? WHERE id = ?", name, id)
	if err != nil {
		return fmt.Errorf("rename group %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check rename group %d rows affected: %w", id, err)
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

type NodeReorderUpdate struct {
	ID      int `json:"id"`
	GroupID int `json:"group_id"`
}

func (db *DB) ReorderNodes(ctx context.Context, updates []NodeReorderUpdate) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reorder nodes tx: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, "UPDATE nodes SET group_id = ?, sort_order = ? WHERE id = ?")
	if err != nil {
		return fmt.Errorf("prepare reorder nodes stmt: %w", err)
	}
	defer stmt.Close()

	for i, u := range updates {
		if _, err := stmt.ExecContext(ctx, u.GroupID, i, u.ID); err != nil {
			return fmt.Errorf("reorder node %d: %w", u.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reorder nodes: %w", err)
	}
	return nil
}

func (db *DB) ActiveUploadIcons(ctx context.Context) (map[string]struct{}, error) {
	rows, err := db.read.QueryContext(ctx, "SELECT DISTINCT icon_source FROM nodes WHERE icon_source LIKE '/uploads/%'")
	if err != nil {
		return nil, fmt.Errorf("query active upload icons: %w", err)
	}
	defer rows.Close()

	active := make(map[string]struct{})
	for rows.Next() {
		var src string
		if err := rows.Scan(&src); err != nil {
			return nil, fmt.Errorf("scan active upload icon: %w", err)
		}
		filename := path.Base(src)
		if filename != "" && filename != "." && filename != "/" {
			active[filename] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active upload icons: %w", err)
	}
	return active, nil
}
