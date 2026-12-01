package sessionbackupproducer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
	"github.com/centauri-ai/coslash/collector/internal/collector"
	"github.com/centauri-ai/coslash/collector/internal/fullsessionrecord"
	"github.com/centauri-ai/coslash/collector/internal/inventory"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	sessionbackupv1 "github.com/centauri-ai/coslash/collector/sessionbackup/v1"
	_ "modernc.org/sqlite"
)

const (
	agentAgy               = "agy"
	artifactSourceAgy      = "agy"
	agySourceKeyIndexRow   = "agy-index-row"
	agySourceKeyTranscript = "agy-transcript"
)

type agyRawMember struct {
	id             string
	parentID       string
	battleID       string
	indexRowJSON   []byte
	transcriptPath string
}

type frozenAgyFamily struct {
	rootID  string
	ids     []string
	members map[string]agyRawMember
	hashes  map[string][]string
	writes  *artifactWriter
}

func (manager *Manager) captureAgy(ctx context.Context, staging string, selection Selection, handle SourceHandle) (*Prepared, error) {
	if handle.Source != vendors.LocalReadSource {
		return nil, captureFailure(sessionbackupv1.ProblemUnsupported, "", false)
	}
	frozenFamily, err := freezeAgyFamily(ctx, staging, inventory.AgyRoot(handle.Home), selection.SessionID, manager.afterRawCopy)
	if err != nil {
		return nil, err
	}
	parsed, metadata, err := collector.LoadVendorFamily(ctx, agentAgy, selection.SessionID)
	if err != nil {
		return nil, processedCaptureFailure(err, sessionbackupv1.KindParsedSessionRecord)
	}
	if len(parsed) != len(frozenFamily.ids) {
		return nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindParsedSessionRecord, false)
	}
	records, err := fullsessionrecord.FromParsedFamily(ctx, selection.SourceID, agentAgy, vendors.LocalReadSource, parsed, metadata)
	if err != nil {
		return nil, processedCaptureFailure(err, sessionbackupv1.KindParsedSessionRecord)
	}
	if len(records) != len(frozenFamily.ids) || len(records) == 0 || len(records) > sessionbackupv1.MaxMembers {
		return nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindParsedSessionRecord, false)
	}
	if records[0].SessionID != selection.SessionID || records[0].ParentSessionID != "" {
		return nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindParsedSessionRecord, false)
	}
	for _, record := range records {
		if _, ok := frozenFamily.members[record.SessionID]; !ok {
			return nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindParsedSessionRecord, false)
		}
	}

	repository, localOnly := repositoryIdentity(ctx, selection.SourceKind, records[0].Session.WorkingDirectory, handle.Enrichment[selection.SessionID])
	if repository == "" {
		localOnly = true
	}
	members := make([]sessionbackupv1.Member, 0, len(records))
	revisions := make([]string, 0, len(records))
	for _, record := range records {
		revision := hashStrings(frozenFamily.hashes[record.SessionID])
		member := sessionbackupv1.Member{
			MemberID:       record.SessionID,
			ParentMemberID: record.ParentSessionID,
			SourceRevision: revision,
		}
		persisted := sessionbackupv1.SynthesisRecord{}
		if manager.synthesis != nil {
			cached, loadErr := manager.synthesis.LoadRecord(agentAgy, record.SessionID)
			if loadErr != nil && !errors.Is(loadErr, fs.ErrNotExist) {
				return nil, captureFailure(sessionbackupv1.ProblemInvalid, sessionbackupv1.KindSynthesis, false)
			}
			if loadErr == nil && cached.Revision == record.Session.LastActivityAtMs {
				persisted = sessionbackupv1.SynthesisRecord{
					Agent:       agentAgy,
					SessionID:   record.SessionID,
					Revision:    cached.Revision,
					Model:       cached.Model,
					GeneratedAt: cached.GeneratedAt,
					Synthesis: fullsessionv1.SessionSynthesis{
						Goals:        append([]string(nil), cached.Synthesis.Goals...),
						Outcome:      cached.Synthesis.Outcome,
						KeyDecisions: append([]string(nil), cached.Synthesis.KeyDecisions...),
						NextStep:     cached.Synthesis.NextStep,
					},
				}
				member.SynthesisRevisionMs = cached.Revision
			}
		}
		members = append(members, member)
		revisions = append(revisions, record.SessionID+":"+revision)
		if err := frozenFamily.writes.addProcessed(ctx, record, handle.Home, selection.SourceKind, repository, localOnly, handle.Enrichment[record.SessionID], persisted); err != nil {
			return nil, processedCaptureFailure(err, "")
		}
	}

	manifest := sessionbackupv1.Manifest{
		RequiredVersions: []string{sessionbackupv1.ParsedRecordVersion, sessionbackupv1.DatabaseRowsVersion, sessionbackupv1.SchemaVersion},
		Source:           sessionbackupv1.SourceIdentity{Kind: selection.SourceKind, SourceID: selection.SourceID, Agent: agentAgy, SourceRevision: hashStrings(revisions)},
		Repository:       manifestRepository(repository),
		Producer:         sessionbackupv1.ProducerIdentity{Name: "coslash", Version: manager.collectorVersion, ParserVersion: manager.parserVersion},
		Family:           sessionbackupv1.FamilyIdentity{FamilyID: selection.SessionID, RootMemberID: selection.SessionID},
		Members:          members,
		Artifacts:        frozenFamily.writes.artifacts,
	}
	frozenManifest, err := sessionbackupv1.FreezeEvidence(manifest, frozenFamily.writes.evidence)
	if err != nil {
		return nil, captureFailure(sessionbackupv1.ProblemInvalid, "", false)
	}
	data, err := sessionbackupv1.Marshal(frozenManifest)
	if err != nil {
		return nil, captureFailure(sessionbackupv1.ProblemInvalid, "", false)
	}
	if err := os.WriteFile(filepath.Join(staging, sessionbackupv1.ManifestFileName), data, 0o600); err != nil {
		return nil, captureFailure(sessionbackupv1.ProblemUnavailable, "", true)
	}
	if _, err := sessionbackupv1.VerifyDirectory(staging); err != nil {
		return nil, captureFailure(sessionbackupv1.ProblemInvalid, "", false)
	}
	return &Prepared{BundleID: frozenManifest.CompleteBackupSHA256, Selection: selection, Manifest: frozenManifest, Coverage: coverage(frozenManifest)}, nil
}

func freezeAgyFamily(ctx context.Context, staging, agyRoot, sessionID string, afterRawCopy func()) (*frozenAgyFamily, error) {
	if !isValidAgyID(sessionID) {
		return nil, captureFailure(sessionbackupv1.ProblemInvalid, "", false)
	}
	resolvedRoot, err := resolveAgyRoot(agyRoot)
	if err != nil {
		return nil, err
	}
	members, ids, err := loadAgyFamilyMembers(ctx, resolvedRoot, sessionID)
	if err != nil {
		return nil, err
	}
	if len(ids) > sessionbackupv1.MaxMembers || 4*len(ids) > sessionbackupv1.MaxArtifacts {
		return nil, captureTooLarge("")
	}

	paths := make([]string, 0, len(ids))
	for _, id := range ids {
		paths = append(paths, members[id].transcriptPath)
	}
	before, err := vendors.FingerprintSourceFilesFresh(ctx, vendors.LocalReadSource, resolvedRoot, paths)
	if err != nil {
		return nil, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawTranscript, true)
	}
	if !withinKnownBounds(before) {
		if exceedsKnownBounds(before) {
			return nil, captureTooLarge(sessionbackupv1.KindRawTranscript)
		}
		return nil, captureFailure(sessionbackupv1.ProblemInvalid, sessionbackupv1.KindRawTranscript, false)
	}

	writes := &artifactWriter{root: staging, ctx: ctx, evidence: map[string]sessionbackupv1.ArtifactEvidence{}}
	hashes := make(map[string][]string, len(ids))
	for _, id := range ids {
		member := members[id]
		rowName := "members/" + id + "/raw/agy-index-row.json"
		rowArtifact := sessionbackupv1.Artifact{
			LogicalName: rowName,
			MemberID:    id,
			Source:      artifactSourceAgy,
			Kind:        sessionbackupv1.KindRawMetadataRows,
			SourceKey:   agySourceKeyIndexRow,
			MediaType:   "application/json",
			Encoding:    sessionbackupv1.EncodingIdentity,
		}
		if err := writes.bytes(rowArtifact, member.indexRowJSON); err != nil {
			return nil, sourceReadFailure(err, sessionbackupv1.KindRawMetadataRows)
		}
		hashes[id] = append(hashes[id], agySourceKeyIndexRow+":"+writes.evidence[rowName].SHA256)

		transcriptName := "members/" + id + "/raw/agy-transcript.jsonl"
		transcriptArtifact := sessionbackupv1.Artifact{
			LogicalName: transcriptName,
			MemberID:    id,
			Source:      artifactSourceAgy,
			Kind:        sessionbackupv1.KindRawTranscript,
			SourceKey:   agySourceKeyTranscript,
			MediaType:   "application/x-ndjson",
			Encoding:    sessionbackupv1.EncodingIdentity,
		}
		if err := writes.stream(ctx, transcriptArtifact, func() (io.ReadCloser, error) {
			return vendors.LocalReadSource.Open(member.transcriptPath)
		}); err != nil {
			return nil, sourceReadFailure(err, sessionbackupv1.KindRawTranscript)
		}
		hashes[id] = append(hashes[id], agySourceKeyTranscript+":"+writes.evidence[transcriptName].SHA256)
	}

	if afterRawCopy != nil {
		afterRawCopy()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	for _, id := range ids {
		member := members[id]
		file, err := vendors.LocalReadSource.Open(member.transcriptPath)
		if err != nil {
			return nil, captureFailure(sessionbackupv1.ProblemUnstable, sessionbackupv1.KindRawTranscript, true)
		}
		hash := sha256.New()
		n, readErr := io.Copy(hash, io.LimitReader(vendors.ContextReader{Ctx: ctx, Reader: file}, sessionbackupv1.MaxArtifactBytes+1))
		closeErr := file.Close()
		evidence := writes.evidence["members/"+id+"/raw/agy-transcript.jsonl"]
		if readErr != nil || closeErr != nil || n != evidence.ByteLength || hex.EncodeToString(hash.Sum(nil)) != evidence.SHA256 {
			return nil, captureFailure(sessionbackupv1.ProblemUnstable, sessionbackupv1.KindRawTranscript, true)
		}
	}
	after, err := vendors.FingerprintSourceFilesFresh(ctx, vendors.LocalReadSource, resolvedRoot, paths)
	if err != nil || !reflect.DeepEqual(before, after) {
		return nil, captureFailure(sessionbackupv1.ProblemUnstable, sessionbackupv1.KindRawTranscript, true)
	}
	afterMembers, afterIDs, err := loadAgyFamilyMembers(ctx, resolvedRoot, sessionID)
	if err != nil || !reflect.DeepEqual(ids, afterIDs) || len(afterMembers) != len(members) {
		return nil, captureFailure(sessionbackupv1.ProblemUnstable, sessionbackupv1.KindRawMetadataRows, true)
	}
	for _, id := range ids {
		if !bytes.Equal(members[id].indexRowJSON, afterMembers[id].indexRowJSON) {
			return nil, captureFailure(sessionbackupv1.ProblemUnstable, sessionbackupv1.KindRawMetadataRows, true)
		}
	}

	return &frozenAgyFamily{
		rootID:  sessionID,
		ids:     ids,
		members: members,
		hashes:  hashes,
		writes:  writes,
	}, nil
}

func resolveAgyRoot(agyRoot string) (string, error) {
	info, err := os.Lstat(agyRoot)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, evalErr := filepath.EvalSymlinks(agyRoot)
		if evalErr != nil {
			if errors.Is(evalErr, fs.ErrNotExist) {
				return "", sourceMissing(sessionbackupv1.KindRawTranscript)
			}
			return "", captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawTranscript, true)
		}
		agyRoot = resolved
		info, err = os.Stat(agyRoot)
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", sourceMissing(sessionbackupv1.KindRawTranscript)
		}
		return "", captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawTranscript, true)
	}
	if !info.IsDir() {
		return "", sourceMissing(sessionbackupv1.KindRawTranscript)
	}
	return agyRoot, nil
}

func loadAgyFamilyMembers(ctx context.Context, agyRoot, sessionID string) (map[string]agyRawMember, []string, error) {
	dbPath := filepath.Join(agyRoot, "conversation_summaries.db")
	dbInfo, err := os.Lstat(dbPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, sourceMissing(sessionbackupv1.KindRawMetadataRows)
		}
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawMetadataRows, true)
	}
	if !dbInfo.Mode().IsRegular() {
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawMetadataRows, false)
	}

	allRows, err := queryAllAgyRows(ctx, dbPath)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawMetadataRows, true)
	}
	target, exists := allRows[sessionID]
	if !exists {
		return nil, nil, sourceMissing(sessionbackupv1.KindRawTranscript)
	}
	if target.parentID != "" {
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawMetadataRows, false)
	}

	rootOf := func(id string) string {
		curr := id
		seen := map[string]bool{curr: true}
		for {
			row, ok := allRows[curr]
			if !ok || row.parentID == "" || seen[row.parentID] {
				return curr
			}
			seen[row.parentID] = true
			curr = row.parentID
		}
	}
	targetBattle := strings.TrimSpace(target.battleID)
	if targetBattle != "" {
		for id, row := range allRows {
			if row.parentID == "" && strings.TrimSpace(row.battleID) == targetBattle && id < sessionID {
				return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawMetadataRows, false)
			}
		}
	}

	inFamily := func(row agyRawMember) bool {
		root := rootOf(row.id)
		if root == sessionID {
			return true
		}
		if targetBattle == "" {
			return false
		}
		rootRow, ok := allRows[root]
		return ok && strings.TrimSpace(rootRow.battleID) == targetBattle
	}

	brainDir := filepath.Join(agyRoot, "brain")
	if info, err := os.Lstat(brainDir); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
	}

	familyMembers := map[string]agyRawMember{}
	ids := []string{}
	for id, row := range allRows {
		if !inFamily(row) {
			continue
		}
		transcriptPath, missing, pathErr := verifiedAgyTranscriptPath(brainDir, id)
		if pathErr != nil {
			return nil, nil, pathErr
		}
		if missing {
			if id == sessionID {
				return nil, nil, sourceMissing(sessionbackupv1.KindRawTranscript)
			}
			// D-16: conversations without a transcript are skipped rather than uploaded index-only.
			continue
		}
		row.transcriptPath = transcriptPath
		familyMembers[id] = row
		ids = append(ids, id)
	}
	for id, member := range familyMembers {
		if id != sessionID && member.parentID != "" {
			if _, ok := familyMembers[member.parentID]; !ok {
				return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
			}
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		if (ids[i] == sessionID) != (ids[j] == sessionID) {
			return ids[i] == sessionID
		}
		return ids[i] < ids[j]
	})
	return familyMembers, ids, nil
}

func queryAllAgyRows(ctx context.Context, dbPath string) (map[string]agyRawMember, error) {
	db, err := sql.Open("sqlite", agyBackupReadOnlyDSN(dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	rows, err := db.QueryContext(ctx, "SELECT * FROM conversation_summaries")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := map[string]agyRawMember{}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		columns := make([]string, 0, len(cols))
		values2 := make([]sessionbackupv1.DatabaseValue, 0, len(cols))
		var id, parentID, battleID string
		for i, col := range cols {
			if col == "raw_summary" {
				// D-02r: never read or export protobuf summary blobs.
				continue
			}
			val := normalizeSQLiteValue(values[i])
			columns = append(columns, col)
			values2 = append(values2, agyDatabaseValue(val))
			if s, ok := val.(string); ok {
				switch col {
				case "conversation_id":
					id = s
				case "parent_conversation_id":
					parentID = s
				case "battle_id":
					battleID = s
				}
			}
		}
		if !isValidAgyID(id) {
			continue
		}
		if parentID != "" && !isValidAgyID(parentID) {
			parentID = ""
		}
		encoded, err := sessionbackupv1.FreezeDatabaseRows(sessionbackupv1.DatabaseRows{
			Database: sessionbackupv1.AgyIndexDatabase,
			Tables: []sessionbackupv1.DatabaseTable{{
				Name:    sessionbackupv1.AgyIndexDatabase,
				Columns: columns,
				Rows:    []sessionbackupv1.DatabaseRow{{MemberID: id, Values: values2}},
			}},
		})
		if err != nil {
			return nil, err
		}
		result[id] = agyRawMember{
			id:           id,
			parentID:     parentID,
			battleID:     battleID,
			indexRowJSON: encoded,
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// agyDatabaseValue maps a normalized SQLite value to the session-backup row
// encoding. Values the contract cannot carry are recorded as null.
func agyDatabaseValue(v any) sessionbackupv1.DatabaseValue {
	switch typed := v.(type) {
	case int64:
		return sessionbackupv1.DatabaseValue{Type: "integer", Value: strconv.FormatInt(typed, 10)}
	case float64:
		return sessionbackupv1.DatabaseValue{Type: "real", Value: fmt.Sprintf("%016x", math.Float64bits(typed))}
	case string:
		if len(typed) <= sessionbackupv1.MaxDatabaseValueBytes {
			return sessionbackupv1.DatabaseValue{Type: "text", Value: typed}
		}
	}
	return sessionbackupv1.DatabaseValue{Type: "null"}
}

func normalizeSQLiteValue(v any) any {
	switch typed := v.(type) {
	case nil:
		return nil
	case []byte:
		if utf8.Valid(typed) {
			return string(typed)
		}
		return nil
	case time.Time:
		return typed.UTC().Format(time.RFC3339Nano)
	default:
		return typed
	}
}

func isValidAgyID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\\x00") && filepath.Base(id) == id
}

func verifiedAgyTranscriptPath(brainDir, id string) (string, bool, error) {
	convDir := filepath.Join(brainDir, id)
	sysDir := filepath.Join(convDir, ".system_generated")
	logsDir := filepath.Join(sysDir, "logs")
	for _, dir := range []string{convDir, sysDir, logsDir} {
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", true, nil
			}
			return "", false, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawTranscript, true)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", false, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
		}
	}
	transcript := filepath.Join(logsDir, "transcript_full.jsonl")
	info, err := os.Lstat(transcript)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", true, nil
		}
		return "", false, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawTranscript, true)
	}
	if !info.Mode().IsRegular() {
		return "", false, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
	}
	return transcript, false, nil
}

func agyBackupReadOnlyDSN(path string) string {
	urlPath := path
	if runtime.GOOS == "windows" {
		urlPath = filepath.ToSlash(path)
		if filepath.VolumeName(path) != "" && !strings.HasPrefix(urlPath, "/") {
			urlPath = "/" + urlPath
		}
	}
	return (&url.URL{
		Scheme: "file",
		Path:   urlPath,
		RawQuery: url.Values{
			"mode":          {"ro"},
			"_query_only":   {"1"},
			"_busy_timeout": {"1000"},
		}.Encode(),
	}).String()
}
