// Package settings keeps what the CLI remembers between runs: the API address in a file, and the token in the
// system keychain. A token is stored per address, so it is never sent to another one.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/zalando/go-keyring"
)

const service = "berth"

// File is the saved configuration.
type File struct {
	APIURL string `json:"api_url,omitempty"`
}

func path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "berth", "config.json"), nil
}

// Load reads the saved configuration. A missing file is an empty one.
func Load() (File, error) {
	p, err := path()
	if err != nil {
		return File{}, nil //nolint:nilerr // no home directory, as in some containers: nothing is saved
	}
	raw, err := os.ReadFile(p) // #nosec G304 -- our own file in the user's configuration folder
	if errors.Is(err, os.ErrNotExist) {
		return File{}, nil
	}
	if err != nil {
		return File{}, err
	}
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return File{}, fmt.Errorf("%s is damaged; delete it and sign in again: %w", p, err)
	}
	return f, nil
}

// Save writes the configuration, readable by the user only.
func Save(f File) error {
	p, err := path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(raw, '\n'), 0o600)
}

// ErrNoKeychain means this machine has no usable system keychain, as on most servers.
var ErrNoKeychain = errors.New("this machine has no usable system keychain. In a pipeline or on a server, set DEPLOYER_TOKEN to a project token instead")

// CheckKeychain makes sure a token can be saved, before asking someone to sign in.
func CheckKeychain() error {
	const probe = "keychain-check"
	if err := keyring.Set(service, probe, "ok"); err != nil {
		return fmt.Errorf("%w (%w)", ErrNoKeychain, err)
	}
	return keyring.Delete(service, probe)
}

// Token returns the token saved for an API address, or "" when there is none.
func Token(apiURL string) (string, error) {
	t, err := keyring.Get(service, apiURL)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%w (%w)", ErrNoKeychain, err)
	}
	return t, nil
}

// SaveToken keeps the token for an API address.
func SaveToken(apiURL, token string) error { return keyring.Set(service, apiURL, token) }

// DeleteToken forgets the token for an API address.
func DeleteToken(apiURL string) error {
	if err := keyring.Delete(service, apiURL); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}
