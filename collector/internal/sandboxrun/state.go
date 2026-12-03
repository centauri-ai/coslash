package sandboxrun

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/atomicfile"
)

const stateName = "run.json"

// State is one claimed run, kept private in the state directory. It is the
// only place the run credential is stored; it never goes on a command line.
type State struct {
	Hub        string    `json:"hub"`
	RunID      string    `json:"runId"`
	Credential string    `json:"credential,omitempty"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Agent      string    `json:"agent"`
	Workspace  string    `json:"workspace"`
	// Home is the effective home directory the agent's store lives under.
	Home string `json:"home,omitempty"`
	// Uploaded maps a session family to the content Hub has accepted.
	Uploaded map[string]string `json:"uploaded"`
	// Finalizing maps a session family to the upload Hub is still publishing.
	Finalizing map[string]Pending `json:"finalizing"`
	// Ended is set by flush --final; the credential is gone after it.
	Ended bool `json:"ended,omitempty"`
}

// Pending is an upload that Hub accepted for publishing but has not
// confirmed yet.
type Pending struct {
	UploadID      string `json:"uploadId"`
	ContentSHA256 string `json:"contentSha256"`
}

// DefaultStateDir is $XDG_STATE_HOME/coslash-sandbox, or
// ~/.local/state/coslash-sandbox.
func DefaultStateDir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "coslash-sandbox"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("cannot find a state directory; pass --state")
	}
	return filepath.Join(home, ".local", "state", "coslash-sandbox"), nil
}

// LoadState reads the run in dir.
func LoadState(dir string) (*State, error) {
	data, err := os.ReadFile(filepath.Join(dir, stateName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("no sandbox run here; run coslash-sandbox start first")
	}
	if err != nil {
		return nil, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, errors.New("sandbox run state is unreadable")
	}
	if state.Uploaded == nil {
		state.Uploaded = map[string]string{}
	}
	if state.Finalizing == nil {
		state.Finalizing = map[string]Pending{}
	}
	return &state, nil
}

// Save writes the run privately and atomically.
func (s *State) Save(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, stateName), data, 0o600, nil)
}

// End forgets the credential and marks the run ended, so no later command
// can use it.
func (s *State) End(dir string) error {
	s.Credential, s.Ended = "", true
	s.Finalizing = map[string]Pending{}
	return s.Save(dir)
}
