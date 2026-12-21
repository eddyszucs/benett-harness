package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// tokenFileMode is the mode of a token file: the credential of the user is
// readable by the user alone.
const tokenFileMode os.FileMode = 0o600

// tokenDirMode is the mode of the directory that holds the token files.
const tokenDirMode os.FileMode = 0o755

// TokenSet is the sign-in of one MCP server.
//
// It is what the authorization server issued: the access token, the refresh
// token when one was issued, when the access token expires and the client
// that asked for it. The client credentials are kept beside the token so a
// refresh happens without another registration, and the token endpoint is
// kept so a refresh happens without another discovery.
type TokenSet struct {
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token,omitempty"`
	TokenType     string    `json:"token_type,omitempty"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	Scope         string    `json:"scope,omitempty"`
	ClientID      string    `json:"client_id,omitempty"`
	ClientSecret  string    `json:"client_secret,omitempty"`
	TokenEndpoint string    `json:"token_endpoint,omitempty"`
}

// TokenStore holds the sign-in of every remote MCP server, one file per
// server in the directory of the user.
type TokenStore struct {
	dir string
}

// NewTokenStore returns a store whose files live in dir.
func NewTokenStore(dir string) *TokenStore {
	return &TokenStore{dir: dir}
}

// ValidateServerName refuses a server name that is not a single file name.
//
// The token file is named after the server, so a name that carries a path
// separator, a drive or the special names "." and ".." would escape the
// directory of the tokens. The accepted names are [A-Za-z0-9._-].
func ValidateServerName(name string) error {
	if name == "" {
		return fmt.Errorf("no server name")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("the server name %q is not a single file name", name)
	}
	if len(name) > 128 {
		return fmt.Errorf("the server name is too long (%d bytes, want at most 128)", len(name))
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return fmt.Errorf("the server name %q is not a single file name (want letters, digits, '.', '_' or '-')", name)
		}
	}
	return nil
}

// path returns the file of a server.
func (s *TokenStore) path(server string) (string, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return "", fmt.Errorf("the token directory of the MCP servers is not configured")
	}
	if err := ValidateServerName(server); err != nil {
		return "", err
	}
	return filepath.Join(s.dir, server+".json"), nil
}

// Load reads the sign-in of a server.
//
// A server that never signed in has no file: the error wraps os.ErrNotExist.
func (s *TokenStore) Load(server string) (TokenSet, error) {
	path, err := s.path(server)
	if err != nil {
		return TokenSet{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return TokenSet{}, fmt.Errorf("no stored sign-in of the MCP server %q: %w", server, os.ErrNotExist)
		}
		return TokenSet{}, fmt.Errorf("read the stored sign-in of the MCP server %q: %w", server, err)
	}
	var ts TokenSet
	if err := json.Unmarshal(data, &ts); err != nil {
		return TokenSet{}, fmt.Errorf("parse the stored sign-in of the MCP server %q: %w", server, err)
	}
	return ts, nil
}

// Save writes the sign-in of a server atomically with mode 0600.
//
// The file is written through a temporary file next to it and renamed into
// place, so a partial write never replaces a working token. Errors never
// carry the values of the token.
func (s *TokenStore) Save(server string, ts TokenSet) error {
	path, err := s.path(server)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, tokenDirMode); err != nil {
		return fmt.Errorf("create the token directory of the MCP servers: %w", err)
	}

	data, err := json.MarshalIndent(ts, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the sign-in of the MCP server %q: %w", server, err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(s.dir, ".oauth-*.tmp")
	if err != nil {
		return fmt.Errorf("write the sign-in of the MCP server %q: %w", server, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(tokenFileMode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write the sign-in of the MCP server %q: %w", server, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write the sign-in of the MCP server %q: %w", server, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write the sign-in of the MCP server %q: %w", server, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write the sign-in of the MCP server %q: %w", server, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("write the sign-in of the MCP server %q: %w", server, err)
	}
	cleanup = false
	return nil
}

// Delete removes the sign-in of a server.
//
// A server without a stored sign-in is not an error: logging out twice is
// not a failure.
func (s *TokenStore) Delete(server string) error {
	path, err := s.path(server)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove the stored sign-in of the MCP server %q: %w", server, err)
	}
	return nil
}
