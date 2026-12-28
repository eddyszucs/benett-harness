package cli

// The unified-diff parser: header splitting, the diffBuilder\n// state machine that assembles FileDiffs, and binary-line\n// handling. The git/compute side lives in diff.go.
import (
	"strings"
)

// diffBuilder parses unified diff output into a view while enforcing the
// caps. One builder parses every chunk of a view, so the file and byte
// budgets span the untracked and last-turn chunks too.
type diffBuilder struct {
	view *DiffView

	// bytesUsed is the parsed byte budget spent so far.
	bytesUsed int

	// byteCapHit latches once maxDiffBytes is reached: nothing more is
	// added to the view.
	byteCapHit bool

	// curIndex is the file being parsed, or -1.
	curIndex int

	// curLines is how many lines the current file has added.
	curLines int

	// skipFile reports that the current file was left out by the file cap.
	skipFile bool

	inHunk      bool
	headerPath  string
	oldPath     string
	newPath     string
	binaryPath  string
	oldNull     bool
	newNull     bool
	newFile     bool
	deletedFile bool
	statusSet   bool
}

// newDiffBuilder returns a builder that appends into view.
func newDiffBuilder(view *DiffView) *diffBuilder {
	return &diffBuilder{view: view, curIndex: -1}
}

// parseDiff parses a standalone unified diff into a fresh view.
func parseDiff(text string) *DiffView {
	view := &DiffView{}
	newDiffBuilder(view).parse(text)
	return view
}

// cur returns the file being parsed, or nil.
func (b *diffBuilder) cur() *FileDiff {
	if b.curIndex < 0 || b.curIndex >= len(b.view.Files) {
		return nil
	}
	return &b.view.Files[b.curIndex]
}

// canAddFile reports whether another file fits in the view; a full view is
// marked Truncated.
func (b *diffBuilder) canAddFile() bool {
	if b.byteCapHit || len(b.view.Files) >= maxDiffFiles {
		b.view.Truncated = true
		return false
	}
	return true
}

// addPlaceholder appends a file that has no hunks, respecting the caps.
func (b *diffBuilder) addPlaceholder(file FileDiff) {
	if !b.canAddFile() {
		return
	}
	b.view.Files = append(b.view.Files, file)
	b.curIndex = -1
	b.skipFile = false
}

// startFile begins a new file entry from a `diff --git` header (or from a
// bare `---` line when header is empty).
func (b *diffBuilder) startFile(header string) {
	if !b.canAddFile() {
		b.skipFile = true
		b.curIndex = -1
		b.inHunk = false
		return
	}
	b.skipFile = false
	b.curIndex = len(b.view.Files)
	b.view.Files = append(b.view.Files, FileDiff{})
	b.curLines = 0
	b.inHunk = false
	b.headerPath = ""
	b.oldPath = ""
	b.newPath = ""
	b.binaryPath = ""
	b.oldNull = false
	b.newNull = false
	b.newFile = false
	b.deletedFile = false
	b.statusSet = false
	if header != "" {
		old, newPath := splitDiffHeader(header)
		b.headerPath = old
		if newPath != "" {
			b.headerPath = newPath
		}
	}
}

// splitDiffHeader extracts the two paths of a `diff --git a/X b/Y` line.
func splitDiffHeader(line string) (old, newPath string) {
	rest := strings.TrimPrefix(line, "diff --git ")
	rest = strings.TrimSpace(rest)
	rest = strings.TrimPrefix(rest, "a/")
	if idx := strings.LastIndex(rest, " b/"); idx >= 0 {
		return rest[:idx], rest[idx+3:]
	}
	return rest, rest
}

// trimDiffPath removes the a/ or b/ prefix and a trailing tab from a
// `---`/`+++` path.
func trimDiffPath(path string) string {
	path = strings.TrimSuffix(path, "\t")
	if path == gitNullPath {
		return path
	}
	if strings.HasPrefix(path, "a/") || strings.HasPrefix(path, "b/") {
		return path[2:]
	}
	return path
}

// resolvePathStatus keeps the path and the status of the current file in
// line with the headers seen so far.
func (b *diffBuilder) resolvePathStatus() {
	file := b.cur()
	if file == nil {
		return
	}
	switch {
	case b.oldNull || b.newFile:
		file.Status = "added"
	case b.newNull || b.deletedFile:
		file.Status = "deleted"
	case file.Status == "":
		file.Status = "modified"
	}
	switch {
	case b.newPath != "" && b.newPath != gitNullPath:
		file.Path = b.newPath
	case b.oldPath != "" && b.oldPath != gitNullPath:
		file.Path = b.oldPath
	case b.binaryPath != "":
		file.Path = b.binaryPath
	case file.Path == "":
		file.Path = b.headerPath
	}
}

// addBodyLine adds one line (a hunk header or a hunk line) to the current
// file, applying the per-file line cap and the view-wide byte budget. A
// dropped line is counted in LinesDropped.
func (b *diffBuilder) addBodyLine(cost int, add func(file *FileDiff)) {
	file := b.cur()
	if file == nil {
		return
	}
	if b.byteCapHit || b.curLines >= maxDiffLinesPerFile {
		file.Truncated = true
		file.LinesDropped++
		return
	}
	if b.bytesUsed+cost > maxDiffBytes {
		b.byteCapHit = true
		b.view.Truncated = true
		file.Truncated = true
		file.LinesDropped++
		return
	}
	b.bytesUsed += cost
	b.curLines++
	add(file)
}

// parse parses unified diff text, appending the files to the view and
// enforcing the caps. It returns how many files it added.
func (b *diffBuilder) parse(text string) int {
	before := len(b.view.Files)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			continue
		}

		switch {
		case strings.HasPrefix(line, "diff --git "):
			b.startFile(line)
			continue
		case strings.HasPrefix(line, "--- ") && (b.cur() == nil || b.hasFileHeaders()):
			if b.skipFile {
				continue
			}
			b.startFile("")
			if b.skipFile {
				continue
			}
			b.oldPath = trimDiffPath(strings.TrimSpace(strings.TrimPrefix(line, "--- ")))
			b.oldNull = b.oldPath == gitNullPath
			b.resolvePathStatus()
			continue
		}

		if b.skipFile {
			continue
		}
		file := b.cur()
		if file == nil {
			continue
		}

		switch {
		case strings.HasPrefix(line, "new file mode"):
			b.newFile = true
			b.resolvePathStatus()
		case strings.HasPrefix(line, "deleted file mode"):
			b.deletedFile = true
			b.resolvePathStatus()
		case strings.HasPrefix(line, "--- "):
			b.oldPath = trimDiffPath(strings.TrimSpace(strings.TrimPrefix(line, "--- ")))
			b.oldNull = b.oldPath == gitNullPath
			b.resolvePathStatus()
		case strings.HasPrefix(line, "+++ "):
			b.newPath = trimDiffPath(strings.TrimSpace(strings.TrimPrefix(line, "+++ ")))
			b.newNull = b.newPath == gitNullPath
			b.resolvePathStatus()
		case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "Files ") && strings.HasSuffix(line, " differ"):
			b.parseBinaryLine(file, line)
			b.resolvePathStatus()
		case line == "GIT binary patch":
			file.Binary = true
		case strings.HasPrefix(line, "@@"):
			if file.Binary {
				continue
			}
			b.inHunk = true
			header := line
			b.addBodyLine(len(header)+1, func(file *FileDiff) {
				file.Hunks = append(file.Hunks, Hunk{Header: header})
			})
		case b.inHunk:
			if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "+") {
				if strings.HasPrefix(line, "\\") {
					text := strings.TrimPrefix(strings.TrimPrefix(line, "\\"), " ")
					b.addBodyLine(len(text)+2, func(file *FileDiff) {
						if len(file.Hunks) == 0 {
							return
						}
						hunk := &file.Hunks[len(file.Hunks)-1]
						hunk.Lines = append(hunk.Lines, DiffLine{Kind: '\\', Text: text})
					})
					continue
				}
				b.inHunk = false
				continue
			}
			kind := line[0]
			content := line[1:]
			b.addBodyLine(len(content)+2, func(file *FileDiff) {
				if len(file.Hunks) == 0 {
					return
				}
				hunk := &file.Hunks[len(file.Hunks)-1]
				hunk.Lines = append(hunk.Lines, DiffLine{Kind: kind, Text: content})
			})
		}
	}
	return len(b.view.Files) - before
}

// hasFileHeaders reports whether the current file already has a --- or
// +++ line, which means a second --- line starts a new bare file.
func (b *diffBuilder) hasFileHeaders() bool {
	return b.oldPath != "" || b.newPath != ""
}

// parseBinaryLine reads a `Binary files a/X and b/Y differ` line: it marks
// the file binary and learns its path.
func (b *diffBuilder) parseBinaryLine(file *FileDiff, line string) {
	rest := strings.TrimPrefix(line, "Binary files ")
	rest = strings.TrimPrefix(rest, "Files ")
	rest = strings.TrimSuffix(rest, " differ")
	left, right, ok := strings.Cut(rest, " and ")
	if !ok {
		file.Binary = true
		return
	}
	left = trimDiffPath(strings.TrimSpace(left))
	right = trimDiffPath(strings.TrimSpace(right))
	file.Binary = true
	if left == gitNullPath {
		b.newFile = true
	}
	if right == gitNullPath {
		b.deletedFile = true
	}
	if right != "" && right != gitNullPath {
		b.binaryPath = right
	} else if left != "" && left != gitNullPath {
		b.binaryPath = left
	}
}
