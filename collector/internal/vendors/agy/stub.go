package agy

import (
	"context"
	"errors"

	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

// errNotImplemented marks the skeleton stubs that agy-07 replaces with the
// real vendor assembly in source.go. Delete this file when that lands.
var errNotImplemented = errors.New("agy: vendor assembly not implemented yet")

// Collect returns agy sessions changed since the given Unix millisecond time.
func Collect(ctx context.Context, since int64) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return nil, vendors.EmptySessionMetadata(), nil
}

// GetSessionFacts returns one agy session by conversation ID.
func GetSessionFacts(ctx context.Context, id string) (*vendors.ParsedSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errNotImplemented
}

// GetSessionFamily returns a root conversation with its subagent and battle
// members.
func GetSessionFamily(ctx context.Context, id string) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return nil, nil, errNotImplemented
}
