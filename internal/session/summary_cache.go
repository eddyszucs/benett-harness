package session

import (
	"os"
	"strings"
	"time"
)

// The ListSummaries scan cache: a listing used to rescan every
// transcript in full on every call (the session picker reloads
// per keystroke), so summaries and their lowercased search texts
// are cached per transcript, keyed by size and modification time.

// summaryCacheEntry is one cached ListSummaries scan: the summary
// and the lowercased search texts it can be filtered by, keyed to
// the file's size and modification time. Appends grow the size and
// metadata writes bump the modification time, so either change
// invalidates the entry on the next listing.
type summaryCacheEntry struct {
	size     int64
	modTime  time.Time
	summary  Summary
	blocks   []string
	complete bool
}

// scanForList scans one transcript for a listing, serving the cache
// when the file is unchanged since it was scanned. A hit answers
// the query from the cached search texts (when complete); a miss
// scans fresh and caches the result.
func (s *Store) scanForList(id, query string) (Summary, bool, error) {
	path := s.Path(id)
	needle := strings.ToLower(strings.TrimSpace(query))

	s.summaryMu.Lock()
	if entry, ok := s.summaryCache[path]; ok {
		if info, err := os.Stat(path); err == nil && entry.size == info.Size() && entry.modTime.Equal(info.ModTime()) {
			switch {
			case needle == "":
				s.summaryMu.Unlock()
				return entry.summary, true, nil
			case entry.complete:
				matched := false
				for _, block := range entry.blocks {
					if strings.Contains(block, needle) {
						matched = true
						break
					}
				}
				summary := entry.summary
				s.summaryMu.Unlock()
				return summary, matched, nil
			}
		}
	}
	s.summaryMu.Unlock()

	// The cache identity is captured before the scan and verified
	// after it: a writer appending mid-scan can leave the scan with
	// a truncated prefix, and keying that partial summary under the
	// post-append size would serve it as current until the file
	// changed again. Only an unchanged file gets cached.
	before, beforeErr := os.Stat(path)
	summary, matched, blocks, complete, err := scanTranscriptBlocks(path, query)
	if err != nil {
		return Summary{}, false, err
	}
	unchanged := false
	if beforeErr == nil {
		if after, statErr := os.Stat(path); statErr == nil &&
			after.Size() == before.Size() && after.ModTime().Equal(before.ModTime()) {
			unchanged = true
		}
	}
	if unchanged {
		info := before
		s.summaryMu.Lock()
		if s.summaryCache == nil {
			s.summaryCache = map[string]summaryCacheEntry{}
		}
		s.summaryCache[path] = summaryCacheEntry{
			size: info.Size(), modTime: info.ModTime(),
			summary: summary, blocks: blocks, complete: complete,
		}
		s.summaryMu.Unlock()
	}
	return summary, matched, nil
}
