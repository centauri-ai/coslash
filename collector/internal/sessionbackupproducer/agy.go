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
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
	"github.com/centauri-ai/coslash/collector/internal/collector"
	"github.com/centauri-ai/coslash/collector/internal/fullsessionrecord"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	"github.com/centauri-ai/coslash/collector/internal/vendors/agy"
	sessionbackupv1 "github.com/centauri-ai/coslash/collector/sessionbackup/v1"
	_ "modernc.org/sqlite"
)

var agyBackupIndexColumns = []string{
	"conversation_id",
	"title",
	"preview",
	"status",
	"parent_conversation_id",
	"agent_name",
	"battle_id",
	"winning_conversation_id",
	"workspace_uris",
	"not_fully_idle",
	"killed",
	"nesting_depth",
	"step_count",
	"last_modified_time",
	"created_at",
}

type agyRawMember struct {
	id           string
	parentID     string
	battleID     string
	indexRowJSON []byte
	// invalid marks a row whose values cannot be encoded under the contract.
	// It fails a capture only when the row belongs to the target family.
	invalid        bool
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
	frozenFamily, err := freezeAgyFamilyFromRoots(ctx, staging, agy.RootsForHome(handle.Home), selection.SessionID, manager.afterRawCopy)
	if err != nil {
		return nil, err
	}
	parsed, metadata, err := collector.LoadVendorFamily(ctx, vendors.AgentAgy, selection.SessionID)
	if err != nil {
		return nil, processedCaptureFailure(err, sessionbackupv1.KindParsedSessionRecord)
	}
	if len(parsed) != len(frozenFamily.ids) {
		return nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindParsedSessionRecord, false)
	}
	records, err := fullsessionrecord.FromParsedFamily(ctx, selection.SourceID, vendors.AgentAgy, vendors.LocalReadSource, parsed, metadata)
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
			cached, loadErr := manager.synthesis.LoadRecord(vendors.AgentAgy, record.SessionID)
			if loadErr != nil && !errors.Is(loadErr, fs.ErrNotExist) {
				return nil, captureFailure(sessionbackupv1.ProblemInvalid, sessionbackupv1.KindSynthesis, false)
			}
			if loadErr == nil && cached.Revision == record.Session.LastActivityAtMs {
				persisted = sessionbackupv1.SynthesisRecord{
					Agent:       vendors.AgentAgy,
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
		Source:           sessionbackupv1.SourceIdentity{Kind: selection.SourceKind, SourceID: selection.SourceID, Agent: vendors.AgentAgy, SourceRevision: hashStrings(revisions)},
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

func isSourceMissing(err error) bool {
	var ce *captureError
	return errors.As(err, &ce) && ce.sourceMissing
}

func freezeAgyFamilyFromRoots(ctx context.Context, staging string, agyRoots []string, sessionID string, afterRawCopy func()) (*frozenAgyFamily, error) {
	if !agy.IsSafeID(sessionID) {
		return nil, captureFailure(sessionbackupv1.ProblemInvalid, "", false)
	}
	var (
		resolvedRoot   string
		members        map[string]agyRawMember
		ids            []string
		lastMissingErr error
		candidateErr   error
	)
	for _, root := range agyRoots {
		candidateRoot, err := resolveAgyRoot(root)
		if err != nil {
			if isSourceMissing(err) {
				lastMissingErr = err
			} else if candidateErr == nil {
				candidateErr = err
			}
			continue
		}
		candidateMembers, candidateIDs, err := loadAgyFamilyMembers(ctx, candidateRoot, sessionID)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if isSourceMissing(err) {
				lastMissingErr = err
			} else if candidateErr == nil {
				candidateErr = err
			}
			continue
		}
		resolvedRoot = candidateRoot
		members = candidateMembers
		ids = candidateIDs
		break
	}
	if resolvedRoot == "" {
		if candidateErr != nil {
			return nil, candidateErr
		}
		if lastMissingErr != nil {
			return nil, lastMissingErr
		}
		return nil, sourceMissing(sessionbackupv1.KindRawTranscript)
	}
	return freezeResolvedAgyFamily(ctx, staging, resolvedRoot, sessionID, members, ids, afterRawCopy)
}

func freezeAgyFamily(ctx context.Context, staging, agyRoot, sessionID string, afterRawCopy func()) (*frozenAgyFamily, error) {
	return freezeAgyFamilyFromRoots(ctx, staging, []string{agyRoot}, sessionID, afterRawCopy)
}

func freezeResolvedAgyFamily(ctx context.Context, staging, resolvedRoot, sessionID string, members map[string]agyRawMember, ids []string, afterRawCopy func()) (*frozenAgyFamily, error) {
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
			Source:      sessionbackupv1.ArtifactSourceAgy,
			Kind:        sessionbackupv1.KindRawMetadataRows,
			SourceKey:   sessionbackupv1.SourceKeyAgyIndexRow,
			MediaType:   "application/json",
			Encoding:    sessionbackupv1.EncodingIdentity,
		}
		if err := writes.bytes(rowArtifact, member.indexRowJSON); err != nil {
			return nil, sourceReadFailure(err, sessionbackupv1.KindRawMetadataRows)
		}
		hashes[id] = append(hashes[id], sessionbackupv1.SourceKeyAgyIndexRow+":"+writes.evidence[rowName].SHA256)

		transcriptName := "members/" + id + "/raw/agy-transcript.jsonl"
		transcriptArtifact := sessionbackupv1.Artifact{
			LogicalName: transcriptName,
			MemberID:    id,
			Source:      sessionbackupv1.ArtifactSourceAgy,
			Kind:        sessionbackupv1.KindRawTranscript,
			SourceKey:   sessionbackupv1.SourceKeyAgyTranscript,
			MediaType:   "application/x-ndjson",
			Encoding:    sessionbackupv1.EncodingIdentity,
		}
		if err := writes.stream(ctx, transcriptArtifact, func() (io.ReadCloser, error) {
			return vendors.LocalReadSource.Open(member.transcriptPath)
		}); err != nil {
			return nil, sourceReadFailure(err, sessionbackupv1.KindRawTranscript)
		}
		hashes[id] = append(hashes[id], sessionbackupv1.SourceKeyAgyTranscript+":"+writes.evidence[transcriptName].SHA256)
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
	dbPath := agy.IndexDBPath(agyRoot)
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
		if errors.Is(err, sessionbackupv1.ErrInvalid) {
			return nil, nil, captureFailure(sessionbackupv1.ProblemInvalid, sessionbackupv1.KindRawMetadataRows, false)
		}
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawMetadataRows, true)
	}
	if _, exists := allRows[sessionID]; !exists {
		return nil, nil, sourceMissing(sessionbackupv1.KindRawTranscript)
	}

	// Only the target conversation and its family are verified and encoded, so
	// an unrelated conversation with a bad path or value cannot fail this backup.
	if _, _, pathErr := agy.VerifyTranscriptPath(agyRoot, sessionID); pathErr != nil {
		if errors.Is(pathErr, fs.ErrNotExist) {
			return nil, nil, sourceMissing(sessionbackupv1.KindRawTranscript)
		}
		if errors.Is(pathErr, vendors.ErrInvalidData) {
			return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
		}
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawTranscript, true)
	}

	families, err := agy.Families(ctx, agyRoot)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawMetadataRows, true)
	}

	var targetFamily *agy.Family
	for i := range families {
		if families[i].ID == sessionID {
			targetFamily = &families[i]
			break
		}
	}
	if targetFamily == nil || len(targetFamily.MemberIDs) == 0 {
		return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawMetadataRows, false)
	}

	ids := append([]string(nil), targetFamily.MemberIDs...)
	familyMembers := make(map[string]agyRawMember, len(ids))
	for _, id := range ids {
		row, ok := allRows[id]
		if !ok {
			return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
		}
		if row.invalid {
			return nil, nil, captureFailure(sessionbackupv1.ProblemInvalid, sessionbackupv1.KindRawMetadataRows, false)
		}
		tPath, _, pathErr := agy.VerifyTranscriptPath(agyRoot, id)
		if pathErr != nil {
			if errors.Is(pathErr, fs.ErrNotExist) {
				return nil, nil, sourceMissing(sessionbackupv1.KindRawTranscript)
			}
			if errors.Is(pathErr, vendors.ErrInvalidData) {
				return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
			}
			return nil, nil, captureFailure(sessionbackupv1.ProblemUnreadable, sessionbackupv1.KindRawTranscript, true)
		}
		row.transcriptPath = tPath
		familyMembers[id] = row
	}
	// A child of a family member that the vendor left out (for example because
	// its brain directory is a symlink) is rejected, not silently dropped; a
	// child without a transcript is still skipped (D-16).
	for id, row := range allRows {
		if _, in := familyMembers[id]; in || row.parentID == "" {
			continue
		}
		if _, parentIn := familyMembers[row.parentID]; !parentIn {
			continue
		}
		if _, _, pathErr := agy.VerifyTranscriptPath(agyRoot, id); pathErr != nil && !errors.Is(pathErr, fs.ErrNotExist) {
			return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
		}
	}
	for id, member := range familyMembers {
		if id != sessionID && member.parentID != "" {
			if _, ok := familyMembers[member.parentID]; !ok {
				return nil, nil, captureFailure(sessionbackupv1.ProblemUnattributable, sessionbackupv1.KindRawTranscript, false)
			}
		}
	}
	return familyMembers, ids, nil
}

func selectAgyIndexColumns(ctx context.Context, db *sql.DB) ([]string, error) {
	pragmaRows, err := db.QueryContext(ctx, "PRAGMA table_info(conversation_summaries)")
	if err != nil {
		return nil, err
	}
	present := map[string]bool{}
	for pragmaRows.Next() {
		var (
			cid, notNull, pk int
			name, colType    string
			defaultVal       sql.NullString
		)
		if err := pragmaRows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			_ = pragmaRows.Close()
			return nil, err
		}
		present[strings.ToLower(name)] = true
	}
	if err := pragmaRows.Err(); err != nil {
		_ = pragmaRows.Close()
		return nil, err
	}
	if err := pragmaRows.Close(); err != nil {
		return nil, err
	}
	if !present["conversation_id"] {
		return nil, fmt.Errorf("missing conversation_id column")
	}
	cols := make([]string, 0, len(agyBackupIndexColumns))
	for _, col := range agyBackupIndexColumns {
		if present[col] {
			cols = append(cols, col)
		}
	}
	return cols, nil
}

func queryAllAgyRows(ctx context.Context, dbPath string) (map[string]agyRawMember, error) {
	db, err := sql.Open("sqlite", agy.ReadOnlyDSN(dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	cols, err := selectAgyIndexColumns(ctx, db)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT "+strings.Join(cols, ", ")+" FROM conversation_summaries ORDER BY conversation_id ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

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
		values2 := make([]sessionbackupv1.DatabaseValue, 0, len(cols))
		var id, parentID, battleID string
		invalid := false
		for i, col := range cols {
			dbVal, valErr := agyDatabaseValue(values[i])
			if valErr != nil {
				invalid = true
				// Keep reading the identity columns so the row can still be
				// attributed; its values are never encoded.
				if s, ok := values[i].(string); ok && utf8.ValidString(s) {
					dbVal = sessionbackupv1.DatabaseValue{Type: "text", Value: s}
				} else {
					continue
				}
			}
			values2 = append(values2, dbVal)
			if dbVal.Type == "text" {
				switch col {
				case "conversation_id":
					id = dbVal.Value
				case "parent_conversation_id":
					parentID = dbVal.Value
				case "battle_id":
					battleID = dbVal.Value
				}
			}
		}
		if !agy.IsSafeID(id) {
			continue
		}
		if parentID != "" && !agy.IsSafeID(parentID) {
			parentID = ""
		}
		if invalid {
			result[id] = agyRawMember{id: id, parentID: parentID, battleID: battleID, invalid: true}
			continue
		}
		encoded, err := sessionbackupv1.FreezeDatabaseRows(sessionbackupv1.DatabaseRows{
			Database: sessionbackupv1.AgyIndexDatabase,
			Tables: []sessionbackupv1.DatabaseTable{{
				Name:    sessionbackupv1.AgyIndexDatabase,
				Columns: cols,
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

// agyDatabaseValue maps a SQLite value to the session-backup row encoding and
// fails the capture when a value cannot be represented under the contract.
func agyDatabaseValue(v any) (sessionbackupv1.DatabaseValue, error) {
	switch typed := v.(type) {
	case nil:
		return sessionbackupv1.DatabaseValue{Type: "null"}, nil
	case int64:
		return sessionbackupv1.DatabaseValue{Type: "integer", Value: strconv.FormatInt(typed, 10)}, nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return sessionbackupv1.DatabaseValue{}, fmt.Errorf("%w: non-finite float", sessionbackupv1.ErrInvalid)
		}
		return sessionbackupv1.DatabaseValue{Type: "real", Value: fmt.Sprintf("%016x", math.Float64bits(typed))}, nil
	case string:
		if !utf8.ValidString(typed) || len(typed) > sessionbackupv1.MaxDatabaseValueBytes {
			return sessionbackupv1.DatabaseValue{}, fmt.Errorf("%w: invalid text value", sessionbackupv1.ErrInvalid)
		}
		return sessionbackupv1.DatabaseValue{Type: "text", Value: typed}, nil
	case []byte:
		if !utf8.Valid(typed) || len(typed) > sessionbackupv1.MaxDatabaseValueBytes {
			return sessionbackupv1.DatabaseValue{}, fmt.Errorf("%w: invalid byte value", sessionbackupv1.ErrInvalid)
		}
		return sessionbackupv1.DatabaseValue{Type: "text", Value: string(typed)}, nil
	case time.Time:
		return sessionbackupv1.DatabaseValue{Type: "text", Value: typed.UTC().Format(time.RFC3339Nano)}, nil
	default:
		return sessionbackupv1.DatabaseValue{}, fmt.Errorf("%w: unsupported SQLite value %T", sessionbackupv1.ErrInvalid, v)
	}
}
