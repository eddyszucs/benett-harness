package factories

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// The store keeps what outlives a session: the approvals of project
// factories and the ledgers that /factory report reads.
//
// It lives under ~/.benett/factories/.state, next to the library and not in
// the project. A file inside the repository cannot approve a factory of
// that repository: an approval is a decision of the user, and it is stored
// where only the user writes.

// approvalFile is the name of the trust store.
const approvalFile = "trust.json"

// ledgerDir is the name of the directory that holds the ledgers.
const ledgerDir = "ledger"

// Store is the persistent state of the factories of the user.
type Store struct {
	dir string

	// redact masks the credential-shaped strings before a ledger reaches
	// the disk. The composition root passes the redaction of the
	// transcript, so there is one list of credential shapes.
	redact func(string) string
}

// NewStore returns a store rooted in a directory.
func NewStore(dir string) *Store {
	return &Store{dir: dir, redact: func(text string) string { return text }}
}

// SetRedact installs the redaction applied to a ledger before it is
// written.
//
// A ledger holds the evidence of a run, and the evidence of a shell trigger
// is a command line: a command can carry a token in a header or a URL. The
// in-memory copy keeps what the user is looking at; the copy at rest is
// masked, the way a transcript is.
func (s *Store) SetRedact(redact func(string) string) {
	if redact != nil {
		s.redact = redact
	}
}

// Dir returns the directory of the store.
func (s *Store) Dir() string {
	return s.dir
}

// trustDocument is the shape of the trust store.
type trustDocument struct {
	// Projects maps the canonical path of a project to the approvals of
	// that project: factory id to content hash.
	Projects map[string]map[string]string `json:"projects"`
}

// load caps: the state files are the user's own, and a corrupted or
// enormous file must not be read into the session.
const (
	maxTrustFileBytes  = 4 * 1024 * 1024
	maxLedgerFileBytes = 16 * 1024 * 1024
)

// LoadTrust reads the approvals.
//
// A trust file that does not parse yields no approvals and an error: a file
// that cannot be read must not become an approval, and it must not stop the
// session either.
func (s *Store) LoadTrust() (map[string]map[string]string, error) {
	path := filepath.Join(s.dir, approvalFile)
	data, err := readCapped(path, maxTrustFileBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]map[string]string{}, nil
		}
		return nil, fmt.Errorf("read the factory approvals %s: %w", path, err)
	}

	var document trustDocument
	if err := json.Unmarshal(trimBOM(data), &document); err != nil {
		return nil, fmt.Errorf("parse the factory approvals %s: %w", path, err)
	}
	if document.Projects == nil {
		document.Projects = map[string]map[string]string{}
	}

	// The keys are re-canonicalized: a project that was approved on a
	// machine is approved at the path it has today, and a path that was
	// written by another platform is normalized on the way in.
	clean := make(map[string]map[string]string, len(document.Projects))
	for project, entries := range document.Projects {
		clean[CanonicalKey(project)] = entries
	}
	return clean, nil
}

// SaveTrust writes the approvals.
func (s *Store) SaveTrust(trust map[string]map[string]string) error {
	document := trustDocument{Projects: trust}
	if document.Projects == nil {
		document.Projects = map[string]map[string]string{}
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("render the factory approvals: %w", err)
	}
	return s.writeFile(approvalFile, append(data, '\n'))
}

// SaveLedger writes the ledger of a session.
//
// The ledger is masked before it is written: the evidence of a run can
// carry a command line, and a command line can carry a credential. The
// copy at rest is redacted; the session in memory keeps what the user is
// looking at.
func (s *Store) SaveLedger(ledger *Ledger) error {
	if ledger == nil || ledger.SessionID == "" {
		return nil
	}
	data, err := json.Marshal(redactedLedger(ledger, s.redact))
	if err != nil {
		return fmt.Errorf("render the factory ledger of %s: %w", ledger.SessionID, err)
	}
	return s.writeFile(filepath.Join(ledgerDir, ledger.SessionID+".json"), append(data, '\n'))
}

// LoadLedger reads the ledger of a session.
func (s *Store) LoadLedger(sessionID string) (*Ledger, bool, error) {
	path := filepath.Join(s.dir, ledgerDir, sessionID+".json")
	data, err := readCapped(path, maxLedgerFileBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read the factory ledger %s: %w", path, err)
	}
	var ledger Ledger
	if err := json.Unmarshal(data, &ledger); err != nil {
		return nil, false, fmt.Errorf("parse the factory ledger %s: %w", path, err)
	}
	if ledger.Runs == nil {
		ledger.Runs = map[string]*Run{}
	}
	for _, run := range ledger.Runs {
		if run.Factory.Engage == nil {
			run.Factory.Engage = []Predicate{}
		}
		if run.Factory.State == nil {
			run.Factory.State = []Predicate{}
		}
	}
	return &ledger, true, nil
}

// Ledgers reads every persisted ledger, newest first.
//
// A file that does not parse is reported and skipped: one broken ledger
// must not take the report down.
func (s *Store) Ledgers() ([]*Ledger, []error) {
	dir := filepath.Join(s.dir, ledgerDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, []error{fmt.Errorf("read the factory ledgers %s: %w", dir, err)}
	}

	type fileEntry struct {
		name string
		mod  int64
	}
	var files []fileEntry
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		var modified int64
		if err == nil {
			modified = info.ModTime().UnixNano()
		}
		files = append(files, fileEntry{name: entry.Name(), mod: modified})
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].mod > files[j].mod })

	var ledgers []*Ledger
	var warnings []error
	for _, file := range files {
		id := strings.TrimSuffix(file.name, ".json")
		ledger, ok, err := s.LoadLedger(id)
		if err != nil {
			warnings = append(warnings, err)
			continue
		}
		if ok {
			ledgers = append(ledgers, ledger)
		}
	}
	return ledgers, warnings
}

// writeFile writes a file below the store, creating the directory.
//
// The file is readable by the user alone, the way a transcript is: a ledger
// carries evidence, and the evidence of a shell trigger carries a command
// line. The directory is the ordinary one, so the listing is not a secret.
func (s *Store) writeFile(relative string, data []byte) error {
	path := filepath.Join(s.dir, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}

	// Write beside the target and rename: a session that dies while the
	// ledger is written keeps the ledger it had, and never a half one.
	temp := path + ".tmp"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", temp, err)
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// redactedLedger returns the copy of a ledger that is written to disk.
//
// The redaction is applied to the strings of the evidence and not to the
// marshaled document: a redactor that ever introduced a quote or a
// backslash would break the JSON, and a ledger that does not parse is a
// session that is lost. The body of the factory is not redacted: it is the
// file the user already has, and the linter refuses one that looks like it
// carries a credential.
func redactedLedger(ledger *Ledger, redact func(string) string) *Ledger {
	if redact == nil {
		return ledger
	}

	copied := *ledger
	copied.Order = append([]string(nil), ledger.Order...)
	copied.PromptKeys = append([]string(nil), ledger.PromptKeys...)

	copied.Runs = make(map[string]*Run, len(ledger.Runs))
	for id, run := range ledger.Runs {
		entry := *run
		entry.Evidence.Rule = redact(entry.Evidence.Rule)
		entry.Evidence.Detail = redact(entry.Evidence.Detail)
		entry.EngagedBy = redact(entry.EngagedBy)
		entry.Steps = make(map[int]StepState, len(run.Steps))
		for number, state := range run.Steps {
			state.Evidence = redact(state.Evidence)
			state.Reason = redact(state.Reason)
			entry.Steps[number] = state
		}
		copied.Runs[id] = &entry
	}

	copied.Candidates = make([]Candidate, len(ledger.Candidates))
	for i, candidate := range ledger.Candidates {
		candidate.Rule = redact(candidate.Rule)
		candidate.Evidence = redact(candidate.Evidence)
		copied.Candidates[i] = candidate
	}

	copied.IntentSuppressions = make([]IntentSuppression, len(ledger.IntentSuppressions))
	for i, suppression := range ledger.IntentSuppressions {
		suppression.Detail = redact(suppression.Detail)
		copied.IntentSuppressions[i] = suppression
	}

	return &copied
}

// CanonicalKey is the identity of a directory.
//
// A project is the same project however its path is spelled, and on Windows
// the same directory in another case is the same directory.
func CanonicalKey(path string) string {
	if path == "" {
		return ""
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	absolute = filepath.Clean(absolute)
	if runtime.GOOS == "windows" {
		absolute = strings.ToLower(absolute)
	}
	return absolute
}
