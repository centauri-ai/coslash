package syncv4

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
	"github.com/centauri-ai/coslash/collector/internal/fullsessionrecord"
	"github.com/centauri-ai/coslash/collector/internal/hubclient"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/sessionbackupproducer"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	sessionbackupv1 "github.com/centauri-ai/coslash/collector/sessionbackup/v1"
)

func TestAgyFamilyDiscoveryAndUpload(t *testing.T) {
	if got := agentLabel(vendors.AgentAgy); got != "Antigravity" {
		t.Fatalf("agentLabel(agy) = %q, want Antigravity", got)
	}

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	entrypoint := vendors.AgentAgy
	model := "gemini-4-carbon"
	output := "ok\n"
	subDuration, subTurn := 4_000, 1

	childSession := &session.Session{
		Agent:            vendors.AgentAgy,
		ID:               "agy-child",
		ParentSessionID:  "agy-root",
		WorkingDirectory: "/workspace/coslash",
		StartedAt:        now.Add(-9 * time.Minute).UnixMilli(),
		LastActivityTime: now.Add(-6 * time.Minute).UnixMilli(),
		Entrypoint:       &entrypoint,
		Tokens: map[string]session.ModelTokens{
			model: {InputTokens: 500, OutputTokens: 20},
		},
		SessionDetails: session.SessionDetails{
			Model:    &model,
			Turns:    1,
			ToolUses: 1,
		},
	}
	session.AttachCost(childSession, nil)
	if childSession.Cost == nil || len(childSession.UnpricedModels) != 0 {
		t.Fatalf("child cost = %v, unpriced = %v", childSession.Cost, childSession.UnpricedModels)
	}

	rootSession := &session.Session{
		Agent:            vendors.AgentAgy,
		ID:               "agy-root",
		WorkingDirectory: "/workspace/coslash",
		StartedAt:        now.Add(-10 * time.Minute).UnixMilli(),
		LastActivityTime: now.Add(-5 * time.Minute).UnixMilli(),
		Entrypoint:       &entrypoint,
		Tokens: map[string]session.ModelTokens{
			model: {InputTokens: 1_000, OutputTokens: 200, CacheReadInputTokens: 500},
		},
		Subagents: []session.Subagent{{
			ID:            "agy-child",
			Name:          "Research subagent",
			Model:         &model,
			Status:        "returned",
			Task:          "inspect contracts",
			Result:        "verified",
			DurationMs:    &subDuration,
			SpawnedAtTurn: &subTurn,
			ToolUses:      1,
			Commands:      []session.SubagentCommand{{Label: "test", Command: "go test ./...", Output: &output}},
			Tokens:        session.Clone(childSession).Tokens,
			Cost:          session.ClonePointer(childSession.Cost),
		}},
		SessionDetails: session.SessionDetails{
			Model:          &model,
			Turns:          2,
			ToolUses:       2,
			Commands:       []string{"go test ./..."},
			CommandOutputs: []*string{&output},
		},
	}
	session.AttachCost(rootSession, nil)
	wantRootCost := int64(math.Round(session.EstimatedCost(rootSession.Tokens) * 1e6))
	wantChildCost := int64(math.Round(session.EstimatedCost(childSession.Tokens) * 1e6))
	if wantRootCost == 0 || wantChildCost == 0 {
		t.Fatal("expected priced Antigravity usage for both family members")
	}
	detailRevision, err := session.LocalDetailRevision(t.Context(), *rootSession)
	if err != nil {
		t.Fatal(err)
	}
	rootSession.DetailRevision = detailRevision

	rootParsed := &vendors.ParsedSession{Session: rootSession}
	childParsed := &vendors.ParsedSession{Session: childSession, ParentID: "agy-root"}

	rootRecord, err := fullsessionrecord.FromSession("local", *rootParsed.Session)
	if err != nil {
		t.Fatalf("FromSession(root): %v", err)
	}
	childRecord, err := fullsessionrecord.FromSession("local", *childParsed.Session)
	if err != nil {
		t.Fatalf("FromSession(child): %v", err)
	}
	rootRecordBytes, err := fullsessionv1.Marshal(rootRecord)
	if err != nil {
		t.Fatal(err)
	}
	childRecordBytes, err := fullsessionv1.Marshal(childRecord)
	if err != nil {
		t.Fatal(err)
	}

	repository := "github.com/centauri-ai/coslash"
	enrichmentBytes, err := sessionbackupv1.MarshalEnrichment(sessionbackupv1.Enrichment{
		Repository: &repository,
	})
	if err != nil {
		t.Fatal(err)
	}
	indexRowsFor := func(memberID, parentID string) []byte {
		rows, err := sessionbackupv1.FreezeDatabaseRows(sessionbackupv1.DatabaseRows{
			Database: "conversation_summaries",
			Tables: []sessionbackupv1.DatabaseTable{{
				Name:    "conversation_summaries",
				Columns: []string{"conversation_id", "parent_conversation_id"},
				Rows: []sessionbackupv1.DatabaseRow{{
					MemberID: memberID,
					Values: []sessionbackupv1.DatabaseValue{
						{Type: "text", Value: memberID},
						{Type: "text", Value: parentID},
					},
				}},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	blobs := map[string][]byte{}
	artifacts := []sessionbackupv1.Artifact{}
	for _, member := range []struct {
		id, parent  string
		record      fullsessionv1.Record
		recordBytes []byte
	}{
		{"agy-root", "", rootRecord, rootRecordBytes},
		{"agy-child", "agy-root", childRecord, childRecordBytes},
	} {
		prefix := "members/" + member.id
		rowsName := prefix + "/raw/agy-index-row.json"
		transcriptName := prefix + "/raw/agy-transcript.jsonl"
		parsedName := prefix + "/processed/full-session-record.json"
		enrichmentName := prefix + "/processed/enrichment.json"
		blobs[rowsName] = indexRowsFor(member.id, member.parent)
		blobs[transcriptName] = []byte("{\"step_index\":0,\"type\":\"USER_INPUT\",\"status\":\"DONE\",\"content\":\"synthetic\"}\n")
		blobs[parsedName] = member.recordBytes
		blobs[enrichmentName] = enrichmentBytes
		artifacts = append(artifacts,
			sessionbackupv1.Artifact{LogicalName: rowsName, MemberID: member.id, Source: sessionbackupv1.ArtifactSourceAgy, Kind: sessionbackupv1.KindRawMetadataRows, SourceKey: sessionbackupv1.SourceKeyAgyIndexRow, MediaType: "application/json", Encoding: sessionbackupv1.EncodingIdentity},
			sessionbackupv1.Artifact{LogicalName: transcriptName, MemberID: member.id, Source: sessionbackupv1.ArtifactSourceAgy, Kind: sessionbackupv1.KindRawTranscript, SourceKey: sessionbackupv1.SourceKeyAgyTranscript, MediaType: "application/x-ndjson", Encoding: sessionbackupv1.EncodingIdentity},
			sessionbackupv1.Artifact{LogicalName: parsedName, MemberID: member.id, Source: sessionbackupv1.ArtifactSourceCoSlash, Kind: sessionbackupv1.KindParsedSessionRecord, SourceKey: member.record.RevisionID, MediaType: "application/json", Encoding: sessionbackupv1.EncodingIdentity},
			sessionbackupv1.Artifact{LogicalName: enrichmentName, MemberID: member.id, Source: sessionbackupv1.ArtifactSourceCoSlash, Kind: sessionbackupv1.KindSessionEnrichment, SourceKey: "session-overlay", MediaType: "application/json", Encoding: sessionbackupv1.EncodingIdentity},
		)
	}
	frozenManifest, err := sessionbackupv1.Freeze(sessionbackupv1.Manifest{
		RequiredVersions: []string{sessionbackupv1.ParsedRecordVersion, sessionbackupv1.DatabaseRowsVersion, sessionbackupv1.SchemaVersion},
		Source:           sessionbackupv1.SourceIdentity{Kind: sessionbackupv1.SourceLocal, SourceID: "local", Agent: sessionbackupv1.ArtifactSourceAgy, SourceRevision: detailRevision},
		Repository:       sessionbackupv1.RepositoryIdentity{Canonical: repository, VCS: sessionbackupv1.RepositoryVCSGit},
		Producer:         sessionbackupv1.ProducerIdentity{Name: "coslash", Version: "test", ParserVersion: "test"},
		Family:           sessionbackupv1.FamilyIdentity{FamilyID: "agy-root", RootMemberID: "agy-root"},
		Members: []sessionbackupv1.Member{
			{MemberID: "agy-root", SourceRevision: detailRevision},
			{MemberID: "agy-child", ParentMemberID: "agy-root", SourceRevision: "agy-child-rev"},
		},
		Artifacts: artifacts,
	}, blobs)
	if err != nil {
		t.Fatalf("Freeze agy manifest: %v", err)
	}
	manifestBytes, err := sessionbackupv1.Marshal(frozenManifest)
	if err != nil {
		t.Fatal(err)
	}

	spool := t.TempDir()
	bundleDir := filepath.Join(spool, frozenManifest.CompleteBackupSHA256)
	if err := os.MkdirAll(bundleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, sessionbackupv1.ManifestFileName), manifestBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	for logicalName, blob := range blobs {
		target := filepath.Join(bundleDir, filepath.FromSlash(logicalName))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, blob, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	manager := sessionbackupproducer.New(sessionbackupproducer.Options{Root: spool})
	prepared, err := manager.Open(frozenManifest.CompleteBackupSHA256)
	if err != nil {
		t.Fatalf("manager.Open agy bundle: %v", err)
	}

	queue, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	discovered := discoveredEntries([]*session.Session{rootParsed.Session, childParsed.Session}, queue.InstallID(), nil, nil, nil, false)
	if len(discovered) != 1 || discovered[0].Selection.Agent != vendors.AgentAgy || discovered[0].Selection.SessionID != "agy-root" {
		t.Fatalf("discoveredEntries = %+v, want single agy-root entry", discovered)
	}
	if discovered[0].Session.Title != "Antigravity session" || discovered[0].Session.Tokens != 1_700 || discovered[0].Session.CostMicroUSD != wantRootCost {
		t.Fatalf("agy session metadata = %+v, want fallback title Antigravity session, tokens 1700, cost %d", discovered[0].Session, wantRootCost)
	}
	discovered[0].BundleID = prepared.BundleID
	if err := queue.Merge(discovered, now); err != nil {
		t.Fatal(err)
	}

	plan := &hubclient.V4ImportPlan{Version: 1, Window: "all", History: true}
	hub := &grokQueueHub{planHub: &planHub{plan: plan}, records: map[string]fullsessionv1.Record{}}
	runner := &Runner{
		Queue:             queue,
		Backup:            manager,
		Hub:               hub,
		Now:               func() time.Time { return now },
		RequireImportPlan: true,
		Discover: func(context.Context) ([]*session.Session, error) {
			return []*session.Session{rootParsed.Session, childParsed.Session}, nil
		},
	}

	runner.RequestDiscovery()
	if err := runner.SyncOnce(t.Context()); err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	if len(hub.requests) != 1 {
		t.Fatalf("uploads = %d, want 1", len(hub.requests))
	}
	uploaded := hub.requests[0]
	if uploaded.Session.Agent != vendors.AgentAgy || uploaded.Session.Title != "Antigravity session" || uploaded.Session.Tokens != 1_700 || uploaded.Session.CostMicroUSD != wantRootCost {
		t.Fatalf("uploaded session metadata = %+v", uploaded.Session)
	}
	if len(uploaded.Manifest.Artifacts) != 2 {
		t.Fatalf("uploaded manifest artifacts = %+v, want 2 curated parsed records", uploaded.Manifest.Artifacts)
	}
	for _, artifact := range uploaded.Manifest.Artifacts {
		if artifact.Kind != sessionbackupv1.KindParsedSessionRecord {
			t.Fatalf("non-curated artifact uploaded: %+v", artifact)
		}
	}
	root := hub.records["agy-root"]
	if root.Agent != vendors.AgentAgy || root.ParentSessionID != "" || root.Session.CostMicroUSD == nil || *root.Session.CostMicroUSD != wantRootCost {
		t.Fatalf("uploaded root record = %+v, want cost %d", root, wantRootCost)
	}
	child := hub.records["agy-child"]
	if child.Agent != vendors.AgentAgy || child.ParentSessionID != "agy-root" || child.Session.CostMicroUSD == nil || *child.Session.CostMicroUSD != wantChildCost {
		t.Fatalf("uploaded child record = %+v, want cost %d", child, wantChildCost)
	}
}
