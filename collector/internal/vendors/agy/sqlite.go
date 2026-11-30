package agy

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
)

// readOnlyDSN opens agy's SQLite index read-only. It mirrors the OpenCode
// reader: no immutable=1, so recent WAL writes stay visible.
func readOnlyDSN(path string) string {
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

// The index reader (index.go) calls readOnlyDSN; this keeps the skeleton
// lint-clean until it lands.
var _ = readOnlyDSN
