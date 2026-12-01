package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	searchpkg "github.com/centauri-ai/coslash/collector/internal/search"
)

func searchUsage() string {
	return "usage: coslash search <text> " + sessionFiltersUsage() + " | coslash search --status [<id> | sourceId/agent/sessionId]"
}

func searchRequestPath(args []string) (string, error) {
	if len(args) > 0 && args[0] == "--status" {
		return searchStatusPath(args[1:])
	}
	filters, rest, err := parseSessionFilters(args, searchUsage())
	if err != nil {
		return "", err
	}
	if len(rest) != 1 || strings.HasPrefix(rest[0], "-") {
		return "", errors.New(searchUsage())
	}
	text := rest[0]
	parsed := searchpkg.ParseQuery(text)
	for key := range parsed.Filters {
		if key == "repo" || key == "agent" || key == "since" {
			return "", fmt.Errorf("use --%s instead of %s: in the search text", key, key)
		}
		return "", fmt.Errorf("%s: is a browser-only filter", key)
	}
	if len(parsed.Terms) == 0 {
		return "", errors.New("search requires content terms")
	}
	values := url.Values{"q": {text}, "limit": {strconv.Itoa(filters.limit)}}
	if filters.agent != "" {
		values.Set("agent", filters.agent)
	}
	if filters.repo != "" {
		values.Set("repo", filters.repo)
	}
	if filters.since != 0 {
		values.Set("since", strconv.FormatInt(filters.since, 10))
	}
	return "/api/search?" + values.Encode(), nil
}

func searchStatusPath(args []string) (string, error) {
	values := url.Values{}
	if len(args) > 1 {
		return "", errors.New(searchUsage())
	}
	if len(args) == 1 {
		triple := strings.SplitN(args[0], "/", 3)
		if agent, id, ok := parseLocalSessionSelector(args[0]); ok && len(triple) != 3 {
			triple = []string{localSourceID, agent, id}
		}
		if len(triple) != 3 || triple[0] == "" || triple[1] == "" || triple[2] == "" {
			return "", errors.New(searchUsage())
		}
		values.Set("source", triple[0])
		values.Set("agent", triple[1])
		values.Set("session", triple[2])
	}
	return "/api/search/status?" + values.Encode(), nil
}

func runSearch(stdout io.Writer, args []string) error {
	path, err := searchRequestPath(args)
	if err != nil {
		return err
	}
	client, err := newLocalAPIClient()
	if err != nil {
		return err
	}
	data, err := client.request(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if strings.HasPrefix(path, "/api/search/status?") {
		var status any
		if err := decoder.Decode(&status); err != nil {
			return errors.New("invalid search response")
		}
		return json.NewEncoder(stdout).Encode(status)
	}
	var result struct {
		Indexed   json.RawMessage  `json:"indexed"`
		Truncated bool             `json:"truncated"`
		Decisions []map[string]any `json:"decisions"`
		Sessions  []map[string]any `json:"sessions"`
	}
	if err := decoder.Decode(&result); err != nil {
		return errors.New("invalid search response")
	}
	for _, hit := range slices.Concat(result.Decisions, result.Sessions) {
		if err := renameSearchHit(hit); err != nil {
			return err
		}
	}
	return json.NewEncoder(stdout).Encode(result)
}

// renameSearchHit gives a hit the field names of `coslash sessions`: the
// local selector becomes id, name becomes title, and mtime becomes updated_at.
// The API keeps its names because the browser reads them.
func renameSearchHit(hit map[string]any) error {
	mtime, _ := hit["mtime"].(json.Number)
	milliseconds, err := mtime.Int64()
	if err != nil {
		return errors.New("invalid search response")
	}
	if selector, ok := hit["selector"]; ok {
		hit["id"] = selector
	}
	hit["title"] = hit["name"]
	hit["updated_at"] = time.UnixMilli(milliseconds).UTC().Format(time.RFC3339)
	delete(hit, "selector")
	delete(hit, "name")
	delete(hit, "mtime")
	return nil
}
