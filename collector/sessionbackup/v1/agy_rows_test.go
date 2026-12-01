package sessionbackupv1

import "testing"

func TestValidAgyRowsRejectsSummaryAndBlobs(t *testing.T) {
	text := DatabaseValue{Type: "text", Value: "agy-root"}
	rows := func(database, table string, columns []string, value DatabaseValue) DatabaseRows {
		return DatabaseRows{SchemaVersion: DatabaseRowsVersion, Database: database, Tables: []DatabaseTable{{
			Name: table, Columns: columns,
			Rows: []DatabaseRow{{MemberID: "agy-root", Values: []DatabaseValue{value}}},
		}}}
	}
	if !validAgyRows(rows(AgyIndexDatabase, AgyIndexDatabase, []string{"conversation_id"}, text)) {
		t.Fatal("index row rejected")
	}
	for name, candidate := range map[string]DatabaseRows{
		"other database": rows("conversations", AgyIndexDatabase, []string{"conversation_id"}, text),
		"other table":    rows(AgyIndexDatabase, "steps", []string{"conversation_id"}, text),
		"raw_summary":    rows(AgyIndexDatabase, AgyIndexDatabase, []string{"raw_summary"}, text),
		"blob value":     rows(AgyIndexDatabase, AgyIndexDatabase, []string{"title"}, DatabaseValue{Type: "blob", Value: "AA=="}),
	} {
		if validAgyRows(candidate) {
			t.Fatalf("%s accepted", name)
		}
	}
}
