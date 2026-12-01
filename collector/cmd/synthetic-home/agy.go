package main

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	agyIndexDB = ".gemini/antigravity-cli/conversation_summaries.db"
	agyModel   = "gemini-4-carbon-medium"
)

const agySchema = `
CREATE TABLE conversation_summaries (
	conversation_id text,
	title text NOT NULL DEFAULT "",
	preview text NOT NULL DEFAULT "",
	step_count integer NOT NULL DEFAULT 0,
	last_modified_time datetime NOT NULL,
	workspace_uris text NOT NULL,
	status text NOT NULL DEFAULT "",
	source text NOT NULL DEFAULT "",
	project_id text NOT NULL DEFAULT "",
	agent_name text NOT NULL DEFAULT "",
	parent_conversation_id text NOT NULL DEFAULT "",
	nesting_depth integer NOT NULL DEFAULT 0,
	battle_id text NOT NULL DEFAULT "",
	winning_conversation_id text NOT NULL DEFAULT "",
	not_fully_idle numeric NOT NULL DEFAULT false,
	killed numeric NOT NULL DEFAULT false,
	last_user_input_time datetime NOT NULL,
	last_user_input_step_index integer NOT NULL DEFAULT -1,
	app_data_dir text NOT NULL DEFAULT "",
	raw_summary blob,
	group_id text NOT NULL DEFAULT "",
	PRIMARY KEY (conversation_id)
);`

func agyFileURI(dir string) string {
	slashed := filepath.ToSlash(dir)
	if runtime.GOOS == "windows" && filepath.VolumeName(dir) != "" && !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func agyStamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func agySQLTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05+00:00")
}

func agyUserInputStep(index int, at time.Time, request string, includeSettings bool) object {
	ts := agyStamp(at)
	content := fmt.Sprintf("<USER_REQUEST>\n%s\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: %s.\n</ADDITIONAL_METADATA>", request, ts)
	if includeSettings {
		content += "\n<USER_SETTINGS_CHANGE>\nThe user changed setting `Model Selection` from None to Gemini 4 Carbon (Medium). No need to comment on this change if the user doesn't ask about it. If reporting what model you are, please use a human readable name instead of the exact string.\n</USER_SETTINGS_CHANGE>"
	}
	return object{
		"step_index": index,
		"source":     "USER_EXPLICIT",
		"type":       "USER_INPUT",
		"status":     "DONE",
		"created_at": ts,
		"content":    content,
	}
}

func agyPlannerStep(index int, at time.Time, inputTokens, cacheReadTokens, outputTokens int, thinking, content string, toolCalls []object) object {
	row := object{
		"step_index":        index,
		"source":            "MODEL",
		"type":              "PLANNER_RESPONSE",
		"status":            "DONE",
		"created_at":        agyStamp(at),
		"model":             agyModel,
		"input_tokens":      inputTokens,
		"cache_read_tokens": cacheReadTokens,
		"output_tokens":     outputTokens,
	}
	if thinking != "" {
		row["thinking"] = thinking
	}
	if content != "" {
		row["content"] = content
	}
	if len(toolCalls) > 0 {
		row["tool_calls"] = toolCalls
	}
	return row
}

func agyGenericDoneStep(index int, at time.Time, output string) object {
	ts := agyStamp(at)
	return object{
		"step_index": index,
		"source":     "MODEL",
		"type":       "GENERIC",
		"status":     "DONE",
		"created_at": ts,
		"content":    fmt.Sprintf("Created At: %s\nCompleted At: %s\n%s", ts, ts, output),
	}
}

func agyTranscriptRelative(id string) string {
	return path.Join(".gemini/antigravity-cli/brain", id, ".system_generated/logs/transcript_full.jsonl")
}

// writeAgy generates a synthetic Antigravity CLI store modeled on the C-1
// v1520-edit-loop fixture (and a subagent family on index 0).
func (g *generator) writeAgy(r source) error {
	dbFullPath := g.path(agyIndexDB)
	if err := makeParent(dbFullPath); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dbFullPath)
	if err != nil {
		return err
	}
	if _, err := db.Exec("PRAGMA journal_mode=DELETE;"); err != nil {
		_ = db.Close()
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		return err
	}
	if _, err := tx.Exec(agySchema); err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO conversation_summaries (
		conversation_id, title, preview, step_count, last_modified_time, workspace_uris,
		status, source, project_id, agent_name, parent_conversation_id, nesting_depth,
		battle_id, winning_conversation_id, not_fully_idle, killed,
		last_user_input_time, last_user_input_step_index, app_data_dir, raw_summary, group_id
	) VALUES (?, ?, ?, ?, ?, ?, 'CASCADE_RUN_STATUS_IDLE', '', 'default-cli-project', ?, ?, ?, '', '', 0, 0, ?, 0, 'antigravity-cli', NULL, '')`)
	if err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		return err
	}

	var latestEnd time.Time
	for i := range g.opts.sessionsPerAgent {
		t := g.timing(r, i)
		if t.end.After(latestEnd) {
			latestEnd = t.end
		}
		subject := g.topic(r, i)
		cwd := g.projects[i%len(g.projects)]
		relCwd, err := filepath.Rel(g.root, cwd)
		if err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			_ = db.Close()
			return err
		}
		workspaceJSON := compact([]string{agyFileURI(cwd)})

		id := r.uuid()
		transcriptRel := agyTranscriptRelative(id)
		entry := t.entry("agy", id)
		entry.WorkingDirectory = filepath.ToSlash(relCwd)
		entry.Paths = []string{agyIndexDB, transcriptRel}

		c := t.clock(r)
		var steps []object
		userAt := c.next()
		steps = append(steps, agyUserInputStep(0, userAt, subject.prompt(), true))

		changes := 1 + r.IntN(3)
		for change := range changes {
			targetPath := filepath.Join(cwd, subject.file(change))
			planAt := c.next()
			steps = append(steps, agyPlannerStep(
				len(steps), planAt,
				2400+r.IntN(4000), 8000+r.IntN(4000), 120+r.IntN(200),
				"Synthetic edit-loop step reasoning.",
				"",
				[]object{{
					"name": "write_file",
					"args": object{
						"Path":      targetPath,
						"Content":   subject.content(change),
						"Overwrite": true,
					},
				}},
			))
			doneAt := c.next()
			steps = append(steps, agyGenericDoneStep(len(steps), doneAt, "Created file."))
		}
		entry.FileChanges = changes

		if i == 0 {
			childID := r.uuid()
			childTask := "Survey the " + subject.subject + " for the parent task."
			spawnAt := c.next()
			steps = append(steps, agyPlannerStep(
				len(steps), spawnAt,
				2200, 9000, 140,
				"Delegating codebase survey to research subagent.",
				"",
				[]object{{
					"name": "invoke_subagent",
					"args": object{
						"TypeName": "research",
						"Role":     "Synthetic Researcher",
						"Prompt":   childTask,
					},
				}},
			))
			spawnDoneAt := c.next()
			steps = append(steps, agyGenericDoneStep(len(steps), spawnDoneAt, compact(object{"conversationId": childID})))

			childStart := spawnAt
			childEnd := c.next()
			var childLines jsonl
			childLines.add(agyUserInputStep(0, childStart, childTask, false))
			childLines.add(agyPlannerStep(1, childEnd, 1200, 0, 95, "Synthetic subagent reasoning.", "Synthetic survey complete.", nil))
			childRel := agyTranscriptRelative(childID)
			if err := g.write(childRel, childLines.Bytes(), childEnd); err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				_ = db.Close()
				return err
			}
			if _, err := stmt.Exec(childID, "Synthetic survey", "Synthetic survey complete.", 2, agySQLTime(childEnd), workspaceJSON, "research", id, 1, agySQLTime(childStart)); err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				_ = db.Close()
				return err
			}
			entry.Members = append(entry.Members, childID)
			entry.Paths = append(entry.Paths, childRel)
			entry.Labels = append(entry.Labels, "subagent-family")
		}

		finalAt := c.last()
		var body jsonl
		for _, s := range steps {
			body.add(s)
		}
		baseFinal := agyPlannerStep(len(steps), finalAt, 3100, 10200, 210, "Synthetic final response reasoning.", subject.reply(), nil)
		baseLen := body.Len() + len(compact(baseFinal)) + 1
		padThinking := "Synthetic final response reasoning."
		if int64(baseLen) < g.opts.bytesPerSession {
			needed := int(g.opts.bytesPerSession) - baseLen
			padThinking = padThinking + " " + filler(max(64, needed), i)
		}
		body.add(agyPlannerStep(len(steps), finalAt, 3100, 10200, 210, padThinking, subject.reply(), nil))

		if err := g.write(transcriptRel, body.Bytes(), finalAt); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			_ = db.Close()
			return err
		}
		if _, err := stmt.Exec(id, subject.title(), subject.reply(), len(steps)+1, agySQLTime(finalAt), workspaceJSON, "", "", 0, agySQLTime(userAt)); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			_ = db.Close()
			return err
		}
		g.add(entry)
	}

	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		return err
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		return err
	}
	if err := db.Close(); err != nil {
		return err
	}
	if latestEnd.IsZero() {
		latestEnd = g.opts.now
	}
	return os.Chtimes(dbFullPath, latestEnd, latestEnd)
}
