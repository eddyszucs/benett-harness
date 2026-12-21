package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// ModelTotals is the token usage of one model across the scanned sessions.
//
// Input is the total input (uncached plus cache reads and cache writes), the
// same number the transcript stores. It carries tokens only: the price of a
// model is a question of the configuration and lives outside this package.
type ModelTotals struct {
	// Model is the qualified model id, or "unknown" for a call that
	// recorded no model.
	Model string

	// Input is the total input of the calls, including the cache shares.
	Input int

	// Output is the number of tokens the model produced.
	Output int

	// CacheRead and CacheCreation are the cached shares of Input, kept
	// for the breakdown.
	CacheRead     int
	CacheCreation int
}

// DayTotals is the usage of one local calendar day.
type DayTotals struct {
	// Day is the local date, formatted "2006-01-02".
	Day string

	// Input and Output are the total input and output of the day.
	Input  int
	Output int
}

// UsageTotals aggregates the token usage of every readable transcript in the
// store.
//
// since bounds the events by their timestamp: an event before since is not
// counted; a zero since counts every event. workDir, when not empty, keeps
// only the sessions whose recorded working directory is the same directory
// after resolving links and case (Windows); a session that recorded no
// working directory does not match a filter.
//
// The transcripts are streamed line by line and folded like LiveEvents: a
// rewind hides the usage of the events after its target, and a redo brings
// it back. Only the compact totals of the live calls are kept in memory, not
// the transcripts.
//
// The result is deterministic: models are sorted by name and days by date.
func (s *Store) UsageTotals(since time.Time, workDir string) (models []ModelTotals, days []DayTotals, total ModelTotals, err error) {
	ids, err := s.List()
	if err != nil {
		return nil, nil, ModelTotals{}, err
	}

	filterDir := ""
	if workDir != "" {
		filterDir = canonicalDir(workDir)
	}

	byModel := map[string]*ModelTotals{}
	byDay := map[string]*DayTotals{}

	for _, id := range ids {
		scanned, scanErr := scanUsageEvents(s.Path(id))
		if scanErr != nil {
			// A transcript that cannot be read does not hide the rest of
			// the store, the same tolerance the library listing has.
			continue
		}
		if filterDir != "" {
			if scanned.workDir == "" || !samePath(canonicalDir(scanned.workDir), filterDir) {
				continue
			}
		}

		for _, entry := range scanned.entries {
			if !since.IsZero() && entry.when.Before(since) {
				continue
			}

			model := byModel[entry.model]
			if model == nil {
				model = &ModelTotals{Model: entry.model}
				byModel[entry.model] = model
			}
			model.Input += entry.input
			model.Output += entry.output
			model.CacheRead += entry.cacheRead
			model.CacheCreation += entry.cacheCreation

			dayKey := entry.when.Local().Format("2006-01-02")
			day := byDay[dayKey]
			if day == nil {
				day = &DayTotals{Day: dayKey}
				byDay[dayKey] = day
			}
			day.Input += entry.input
			day.Output += entry.output

			total.Input += entry.input
			total.Output += entry.output
			total.CacheRead += entry.cacheRead
			total.CacheCreation += entry.cacheCreation
		}
	}

	models = make([]ModelTotals, 0, len(byModel))
	for _, model := range byModel {
		models = append(models, *model)
	}
	sort.Slice(models, func(i, j int) bool { return models[i].Model < models[j].Model })

	days = make([]DayTotals, 0, len(byDay))
	for _, day := range byDay {
		days = append(days, *day)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Day < days[j].Day })

	return models, days, total, nil
}

// usageEntry is one usage-bearing live event of a transcript.
type usageEntry struct {
	seq           int
	when          time.Time
	model         string
	input         int
	output        int
	cacheRead     int
	cacheCreation int
}

// scannedUsage is what one streaming scan of a transcript yields.
type scannedUsage struct {
	workDir string
	entries []usageEntry
}

// scanUsageEvents streams one transcript and returns the usage of its live
// calls: the assistant messages and the compaction calls.
//
// Only the compact usage entries are kept; the messages, tool results and
// summaries are parsed and dropped line by line. A line that does not parse
// stops the scan and keeps the readable prefix, like the library scan.
func scanUsageEvents(path string) (scannedUsage, error) {
	file, err := os.Open(path)
	if err != nil {
		return scannedUsage{}, fmt.Errorf("session: open the transcript %s: %w", path, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return scannedUsage{}, fmt.Errorf("session: stat the transcript %s: %w", path, err)
	}
	if info.Size() > maxTranscriptBytes {
		return scannedUsage{}, fmt.Errorf(
			"session: the transcript %s is larger than the %d-byte read limit",
			path, maxTranscriptBytes)
	}

	var (
		out          scannedUsage
		live         []usageEntry
		pendingTail  []usageEntry
		pendingValid bool
		currentModel string
	)

	reader := bufio.NewReaderSize(file, 64*1024)
	total := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		total += len(line)
		if total > maxTranscriptBytes {
			return scannedUsage{}, fmt.Errorf(
				"session: the transcript %s is larger than the %d-byte read limit",
				path, maxTranscriptBytes)
		}

		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			var ev Event
			if unmarshalErr := json.Unmarshal([]byte(trimmed), &ev); unmarshalErr != nil {
				break
			}

			switch ev.Type {
			case EventSessionStart:
				if ev.Session != nil {
					if ev.Session.Model != "" {
						currentModel = ev.Session.Model
					}
					if ev.Session.WorkDir != "" {
						out.workDir = ev.Session.WorkDir
					}
				}

			case EventModelSwitch:
				if ev.ModelSwitch != nil && ev.ModelSwitch.Model != "" {
					currentModel = ev.ModelSwitch.Model
				}

			case EventAssistantMessage:
				pendingTail, pendingValid = nil, false
				if ev.Message != nil && ev.Message.Usage != nil {
					live = appendUsageEntry(live, ev, currentModel, ev.Message.Usage)
				}

			case EventCompaction:
				pendingTail, pendingValid = nil, false
				if ev.Compaction != nil && ev.Compaction.Usage != nil {
					live = appendUsageEntry(live, ev, currentModel, ev.Compaction.Usage)
				}

			case EventUserMessage, EventToolCall, EventToolResult, EventSkillInvocation, EventCommandInvocation:
				pendingTail, pendingValid = nil, false

			case EventRewind:
				pendingTail, pendingValid = nil, false
				if ev.Rewind != nil && ev.Rewind.Scope != ScopeCode {
					kept := make([]usageEntry, 0, len(live))
					var tail []usageEntry
					for _, entry := range live {
						if entry.seq > ev.Rewind.TargetSeq {
							tail = append(tail, entry)
							continue
						}
						kept = append(kept, entry)
					}
					live = kept
					pendingTail = tail
					pendingValid = true
				}

			case EventRewindRedo:
				if ev.Rewind != nil && ev.Rewind.Scope != ScopeCode && pendingValid {
					live = append(live, pendingTail...)
				}
				pendingTail, pendingValid = nil, false
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return scannedUsage{}, fmt.Errorf("session: read the transcript %s: %w", path, readErr)
		}
	}

	out.entries = live
	return out, nil
}

// appendUsageEntry turns the usage of one event into a live entry.
func appendUsageEntry(live []usageEntry, ev Event, currentModel string, usage *Usage) []usageEntry {
	model := usage.Model
	if model == "" {
		model = currentModel
	}
	if model == "" {
		model = "unknown"
	}
	return append(live, usageEntry{
		seq:           ev.Seq,
		when:          ev.Time,
		model:         model,
		input:         usage.Input,
		output:        usage.Output,
		cacheRead:     usage.CacheRead,
		cacheCreation: usage.CacheCreation,
	})
}

// canonicalDir resolves a directory to an absolute, link-free path.
func canonicalDir(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

// samePath compares two canonical paths, case-insensitively on Windows.
func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
