package agy

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
)

// ReadOnlyDSN opens agy's SQLite index read-only. It mirrors the OpenCode
// reader: no immutable=1, so recent WAL writes stay visible.
func ReadOnlyDSN(path string) string {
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

func readOnlyDSN(path string) string {
	return ReadOnlyDSN(path)
}
