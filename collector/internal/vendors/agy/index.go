package agy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var errUnsupportedStore = errors.New("unsupported agy store; update agy or coSlash")

var requiredIndexColumns = []string{
	"conversation_id",
	"workspace_uris",
	"status",
	"parent_conversation_id",
	"last_modified_time",
	"step_count",
	"killed",
	"not_fully_idle",
}

type indexRow struct {
	ID, Title, Preview, Status, ParentID, AgentName, BattleID, WinnerID string
	WorkspaceURIs                                                       []string
	NotFullyIdle, Killed, Placeholder                                   bool // Placeholder: zero last_modified_time
	NestingDepth, StepCount                                             int
	LastModified                                                        time.Time
}

func readIndex(ctx context.Context, root string) ([]indexRow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rootInfo, err := os.Stat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !rootInfo.IsDir() {
		return nil, fmt.Errorf("agy: store root is not a directory")
	}

	dbPath := indexDBPath(root)
	dbInfo, err := os.Stat(dbPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if dbInfo.IsDir() {
		return nil, fmt.Errorf("agy: index database path is a directory")
	}

	db, err := sql.Open("sqlite", readOnlyDSN(dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()

	query, err := buildIndexQuery(ctx, db)
	if err != nil {
		return nil, err
	}

	sqlRows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer sqlRows.Close()

	var out []indexRow
	for sqlRows.Next() {
		var (
			row            indexRow
			rawWorkspaces  string
			notFullyIdle   int
			killed         int
			rawLastModTime string
		)
		if err := sqlRows.Scan(
			&row.ID,
			&row.Title,
			&row.Preview,
			&row.Status,
			&row.ParentID,
			&row.AgentName,
			&row.BattleID,
			&row.WinnerID,
			&rawWorkspaces,
			&notFullyIdle,
			&killed,
			&row.NestingDepth,
			&row.StepCount,
			&rawLastModTime,
		); err != nil {
			return nil, err
		}
		if !isSafeID(row.ID) {
			continue
		}
		row.WorkspaceURIs = parseWorkspaceURIs(rawWorkspaces)
		row.NotFullyIdle = notFullyIdle != 0
		row.Killed = killed != 0
		row.LastModified, row.Placeholder = parseIndexTimestamp(rawLastModTime)
		out = append(out, row)
	}
	if err := sqlRows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func buildIndexQuery(ctx context.Context, db *sql.DB) (string, error) {
	var tableCount int
	if err := db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'conversation_summaries'`,
	).Scan(&tableCount); err != nil {
		return "", err
	}
	if tableCount == 0 {
		return "", fmt.Errorf("%w: missing conversation_summaries table", errUnsupportedStore)
	}

	pragmaRows, err := db.QueryContext(ctx, `PRAGMA table_info(conversation_summaries)`)
	if err != nil {
		return "", err
	}
	present := map[string]bool{}
	for pragmaRows.Next() {
		var (
			cid, notNull, pk int
			name, colType    string
			defaultVal       sql.NullString
		)
		if err := pragmaRows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			pragmaRows.Close()
			return "", err
		}
		present[strings.ToLower(name)] = true
	}
	if err := pragmaRows.Err(); err != nil {
		pragmaRows.Close()
		return "", err
	}
	if err := pragmaRows.Close(); err != nil {
		return "", err
	}

	for _, col := range requiredIndexColumns {
		if !present[col] {
			return "", fmt.Errorf("%w: missing column %s", errUnsupportedStore, col)
		}
	}

	return fmt.Sprintf(`SELECT
		CAST(COALESCE(conversation_id, '') AS TEXT),
		%s,
		%s,
		CAST(COALESCE(status, '') AS TEXT),
		CAST(COALESCE(parent_conversation_id, '') AS TEXT),
		%s,
		%s,
		%s,
		CAST(COALESCE(workspace_uris, '') AS TEXT),
		%s,
		%s,
		%s,
		COALESCE(step_count, 0),
		CAST(COALESCE(last_modified_time, '') AS TEXT)
	FROM conversation_summaries
	ORDER BY conversation_id ASC`,
		optionalTextColumn(present, "title"),
		optionalTextColumn(present, "preview"),
		optionalTextColumn(present, "agent_name"),
		optionalTextColumn(present, "battle_id"),
		optionalTextColumn(present, "winning_conversation_id"),
		boolColumnExpr("not_fully_idle"),
		boolColumnExpr("killed"),
		optionalIntColumn(present, "nesting_depth"),
	), nil
}

func optionalTextColumn(present map[string]bool, col string) string {
	if present[col] {
		return "CAST(COALESCE(" + col + ", '') AS TEXT)"
	}
	return "''"
}

func optionalIntColumn(present map[string]bool, col string) string {
	if present[col] {
		return "COALESCE(" + col + ", 0)"
	}
	return "0"
}

func boolColumnExpr(col string) string {
	return "CASE WHEN " + col + " IS NULL OR " + col + " IN (0, '0', 'false', 'FALSE', '') THEN 0 ELSE 1 END"
}

func parseWorkspaceURIs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return []string{}
	}
	var uris []string
	if err := json.Unmarshal([]byte(raw), &uris); err != nil || uris == nil {
		return []string{}
	}
	return uris
}

var indexTimeLayouts = []string{
	"2006-01-02 15:04:05.999999999Z07:00",
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999",
}

func parseIndexTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "0001-01-01") {
		return time.Time{}, true
	}
	for _, layout := range indexTimeLayouts {
		parsed, err := time.Parse(layout, raw)
		if err != nil {
			continue
		}
		parsed = parsed.UTC()
		if parsed.IsZero() || parsed.Year() <= 1 {
			return time.Time{}, true
		}
		return parsed, false
	}
	return time.Time{}, true
}
