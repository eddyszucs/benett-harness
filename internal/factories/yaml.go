package factories

import (
	"fmt"
	"strconv"
	"strings"
)

// This file is a small YAML reader, enough for the frontmatter of a factory.
//
// It is deliberately not a YAML library. The harness has no YAML dependency
// and does not want one, and the frontmatter of a factory is a small,
// regular document: nested mappings, lists, flow collections, quoted
// scalars, comments and the two block scalars. Malformed structure, a
// duplicate key, a tab in the indentation and a second document are refused
// with a message that names the line, because a factory that is silently
// half read is worse than a factory that does not load. Anchors, aliases and
// tags are not resolved: they stay plain scalars.
//
// The upstream factory format is YAML, and a factory is meant to be a file
// that both a plugin and this harness can read, so the subset is the part
// of YAML that a playbook actually uses.
//
// This dialect is a superset of the flat frontmatter of package frontmatter
// (skills, subagents, commands). The deltas between the two — fence errors,
// BOM handling, structure and strictness, body newlines — are documented
// once in the package documentation of internal/frontmatter; read it before
// changing either parser.

// yamlLine is one significant line of a document.
type yamlLine struct {
	indent int
	text   string
	number int
}

// yamlParser reads a document from its significant lines.
type yamlParser struct {
	lines []yamlLine
	pos   int
}

// parseYAML reads one document.
func parseYAML(text string) (any, error) {
	lines, err := yamlLines(text)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, nil
	}

	p := &yamlParser{lines: lines}
	value, err := p.parseNode(lines[0].indent)
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.lines) {
		return nil, fmt.Errorf("line %d: unexpected indentation", p.lines[p.pos].number)
	}
	return value, nil
}

// yamlLines removes the blank lines, the comments and the indentation.
func yamlLines(text string) ([]yamlLine, error) {
	var out []yamlLine
	for i, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		number := i + 1
		line := strings.TrimRight(raw, " \t\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		line = stripYAMLComment(line)
		if strings.TrimSpace(line) == "" {
			continue
		}

		indent := 0
		for indent < len(line) && (line[indent] == ' ' || line[indent] == '\t') {
			if line[indent] == '\t' {
				return nil, fmt.Errorf("line %d: a tab in the indentation", number)
			}
			indent++
		}

		body := line[indent:]
		if strings.TrimSpace(body) == "---" {
			return nil, fmt.Errorf("line %d: a second document in the frontmatter", number)
		}
		out = append(out, yamlLine{indent: indent, text: body, number: number})
	}
	return out, nil
}

// stripYAMLComment removes a comment from a line. A # inside a quoted
// scalar is part of the value; a # that starts a word is a comment.
func stripYAMLComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && c == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return strings.TrimRight(line[:i], " \t")
		}
	}
	return line
}

// parseNode reads the block that starts at the current line.
func (p *yamlParser) parseNode(indent int) (any, error) {
	if p.pos >= len(p.lines) {
		return nil, nil
	}
	line := p.lines[p.pos]
	if line.indent != indent {
		return nil, fmt.Errorf("line %d: unexpected indentation", line.number)
	}
	if isSequenceEntry(line.text) {
		return p.parseSequence(indent)
	}
	return p.parseMapping(indent)
}

// parseSequence reads a block list.
func (p *yamlParser) parseSequence(indent int) ([]any, error) {
	var out []any
	for p.pos < len(p.lines) {
		line := p.lines[p.pos]
		if line.indent != indent || !isSequenceEntry(line.text) {
			break
		}

		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line.text), "-"))
		p.pos++

		if rest == "" {
			// "-" alone: the item is the block below it.
			if p.pos < len(p.lines) && p.lines[p.pos].indent > indent {
				item, err := p.parseNode(p.lines[p.pos].indent)
				if err != nil {
					return nil, err
				}
				out = append(out, item)
				continue
			}
			out = append(out, nil)
			continue
		}

		if isMappingStart(rest) {
			// A mapping whose first entry is on the dash line. The
			// keys that follow it are indented deeper than the dash
			// and belong to the same mapping.
			item := map[string]any{}
			if err := p.parseMappingEntry(rest, line.number, item); err != nil {
				return nil, err
			}
			if p.pos < len(p.lines) && p.lines[p.pos].indent > indent &&
				!isSequenceEntry(p.lines[p.pos].text) {
				childIndent := p.lines[p.pos].indent
				for p.pos < len(p.lines) {
					next := p.lines[p.pos]
					if next.indent != childIndent || isSequenceEntry(next.text) {
						break
					}
					p.pos++
					if err := p.parseMappingEntry(next.text, next.number, item); err != nil {
						return nil, err
					}
				}
			}
			out = append(out, item)
			continue
		}

		value, err := parseFlowValue(rest, line.number)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, nil
}

// parseMapping reads a block mapping.
func (p *yamlParser) parseMapping(indent int) (map[string]any, error) {
	out := map[string]any{}
	for p.pos < len(p.lines) {
		line := p.lines[p.pos]
		if line.indent != indent || isSequenceEntry(line.text) {
			break
		}
		p.pos++
		if err := p.parseMappingEntry(line.text, line.number, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// parseMappingEntry reads one "key: value" entry, including a nested block
// and a block scalar that follow it.
func (p *yamlParser) parseMappingEntry(text string, number int, out map[string]any) error {
	key, rest, ok := splitYAMLKey(text)
	if !ok {
		return fmt.Errorf("line %d: expected key: value", number)
	}
	if _, exists := out[key]; exists {
		return fmt.Errorf("line %d: the key %q appears twice", number, key)
	}

	rest = strings.TrimSpace(rest)
	switch {
	case rest == "":
		if p.pos < len(p.lines) && p.lines[p.pos].indent > p.indentOf(number) {
			value, err := p.parseNode(p.lines[p.pos].indent)
			if err != nil {
				return err
			}
			out[key] = value
			return nil
		}
		out[key] = nil
		return nil

	case isBlockScalarHeader(rest):
		value, err := p.parseBlockScalar(rest, p.indentOf(number))
		if err != nil {
			return err
		}
		out[key] = value
		return nil

	default:
		value, err := parseFlowValue(rest, number)
		if err != nil {
			return err
		}
		out[key] = value
		return nil
	}
}

// indentOf returns the indentation of the line with the given number.
//
// The line that holds a key is always the line that was just consumed, so
// the indentation is read from the parsed lines around the cursor.
func (p *yamlParser) indentOf(number int) int {
	for i := p.pos - 1; i >= 0 && i < len(p.lines); i-- {
		if p.lines[i].number == number {
			return p.lines[i].indent
		}
	}
	return 0
}

// isBlockScalarHeader reports whether a value opens a block scalar.
func isBlockScalarHeader(rest string) bool {
	switch rest {
	case "|", "|-", "|+", ">", ">-", ">+":
		return true
	}
	return false
}

// parseBlockScalar reads the indented lines of a literal ("|") or folded
// (">") scalar.
//
// The default keeps one trailing newline and "-" strips it; "+" keeps what
// the file has. The harness trims the value of a field when it uses it, so
// the difference only matters for a body that is quoted in a field.
func (p *yamlParser) parseBlockScalar(header string, indent int) (string, error) {
	folded := strings.HasPrefix(header, ">")
	strip := strings.HasSuffix(header, "-")
	keep := strings.HasSuffix(header, "+")

	var raw []string
	base := -1
	for p.pos < len(p.lines) {
		line := p.lines[p.pos]
		if line.indent <= indent {
			break
		}
		if base < 0 {
			base = line.indent
		}
		if line.indent < base {
			return "", fmt.Errorf("line %d: the block scalar is not indented consistently", line.number)
		}
		raw = append(raw, strings.Repeat(" ", line.indent-base)+line.text)
		p.pos++
	}

	var text string
	if folded {
		text = strings.Join(raw, " ")
	} else {
		text = strings.Join(raw, "\n")
	}
	switch {
	case strip:
		text = strings.TrimRight(text, "\n")
	case keep:
		text += "\n"
	default:
		text = strings.TrimRight(text, "\n") + "\n"
	}
	return text, nil
}

// isSequenceEntry reports whether a line opens a list item.
func isSequenceEntry(text string) bool {
	trimmed := strings.TrimSpace(text)
	return trimmed == "-" || strings.HasPrefix(trimmed, "- ")
}

// isMappingStart reports whether a scalar starts a "key: value" mapping
// rather than a plain or flow value.
func isMappingStart(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	switch trimmed[0] {
	case '{', '[', '"', '\'':
		return false
	}
	_, _, ok := splitYAMLKey(trimmed)
	return ok
}

// splitYAMLKey splits a "key: value" line at the first colon that is not
// inside quotes.
func splitYAMLKey(text string) (key, rest string, ok bool) {
	var quote byte
	escaped := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && c == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == ':' {
			if i+1 < len(text) && text[i+1] != ' ' && text[i+1] != '\t' {
				// A colon inside a bare word is part of the word,
				// as in "(?i)^git (add|commit)".
				continue
			}
			key = strings.TrimSpace(text[:i])
			if key == "" {
				return "", "", false
			}
			return key, text[i+1:], true
		}
	}
	return "", "", false
}

// parseFlowValue reads a quoted scalar, a flow collection or a plain
// scalar.
func parseFlowValue(text string, number int) (any, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, nil
	}

	switch trimmed[0] {
	case '{':
		reader := &flowReader{text: trimmed, number: number}
		value, err := reader.value()
		if err != nil {
			return nil, err
		}
		reader.skipSpace()
		if !reader.done() {
			return nil, fmt.Errorf("line %d: unexpected text after a flow mapping", number)
		}
		return value, nil
	case '[':
		reader := &flowReader{text: trimmed, number: number}
		value, err := reader.value()
		if err != nil {
			return nil, err
		}
		reader.skipSpace()
		if !reader.done() {
			return nil, fmt.Errorf("line %d: unexpected text after a flow list", number)
		}
		return value, nil
	case '"', '\'':
		value, rest, err := readQuoted(trimmed, number)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(rest) != "" {
			return nil, fmt.Errorf("line %d: unexpected text after a quoted value", number)
		}
		return value, nil
	}

	return plainScalar(trimmed), nil
}

// plainScalar converts an unquoted scalar to the value it stands for.
func plainScalar(text string) any {
	switch strings.ToLower(text) {
	case "null", "~":
		return nil
	case "true":
		return true
	case "false":
		return false
	}
	if value, err := strconv.ParseInt(text, 10, 64); err == nil {
		return value
	}
	if value, err := strconv.ParseFloat(text, 64); err == nil {
		return value
	}
	return text
}

// flowReader reads a flow collection: {key: value, ...} or [a, b].
type flowReader struct {
	text   string
	pos    int
	number int
}

func (r *flowReader) done() bool { return r.pos >= len(r.text) }

func (r *flowReader) peek() byte {
	if r.done() {
		return 0
	}
	return r.text[r.pos]
}

func (r *flowReader) skipSpace() {
	for !r.done() && (r.text[r.pos] == ' ' || r.text[r.pos] == '\t') {
		r.pos++
	}
}

func (r *flowReader) value() (any, error) {
	r.skipSpace()
	switch r.peek() {
	case '{':
		return r.mapping()
	case '[':
		return r.sequence()
	case '"', '\'':
		value, rest, err := readQuoted(r.text[r.pos:], r.number)
		if err != nil {
			return nil, err
		}
		r.pos = len(r.text) - len(rest)
		return value, nil
	default:
		start := r.pos
		for !r.done() {
			c := r.text[r.pos]
			if c == ',' || c == '}' || c == ']' {
				break
			}
			r.pos++
		}
		return plainScalar(strings.TrimSpace(r.text[start:r.pos])), nil
	}
}

func (r *flowReader) mapping() (map[string]any, error) {
	out := map[string]any{}
	r.pos++ // {
	for {
		r.skipSpace()
		if r.done() {
			return nil, fmt.Errorf("line %d: a flow mapping is not closed", r.number)
		}
		if r.peek() == '}' {
			r.pos++
			return out, nil
		}

		var key string
		if r.peek() == '"' || r.peek() == '\'' {
			value, rest, err := readQuoted(r.text[r.pos:], r.number)
			if err != nil {
				return nil, err
			}
			key = fmt.Sprint(value)
			r.pos = len(r.text) - len(rest)
		} else {
			start := r.pos
			for !r.done() && r.text[r.pos] != ':' {
				r.pos++
			}
			key = strings.TrimSpace(r.text[start:r.pos])
		}

		r.skipSpace()
		if r.peek() != ':' {
			return nil, fmt.Errorf("line %d: expected ':' after %q in a flow mapping", r.number, key)
		}
		r.pos++
		if key == "" {
			return nil, fmt.Errorf("line %d: a flow mapping has an empty key", r.number)
		}
		if _, exists := out[key]; exists {
			return nil, fmt.Errorf("line %d: the key %q appears twice", r.number, key)
		}

		value, err := r.value()
		if err != nil {
			return nil, err
		}
		out[key] = value

		r.skipSpace()
		if r.peek() == ',' {
			r.pos++
			continue
		}
		if r.peek() == '}' {
			r.pos++
			return out, nil
		}
		return nil, fmt.Errorf("line %d: expected ',' or '}' in a flow mapping", r.number)
	}
}

func (r *flowReader) sequence() ([]any, error) {
	out := []any{}
	r.pos++ // [
	for {
		r.skipSpace()
		if r.done() {
			return nil, fmt.Errorf("line %d: a flow list is not closed", r.number)
		}
		if r.peek() == ']' {
			r.pos++
			return out, nil
		}
		value, err := r.value()
		if err != nil {
			return nil, err
		}
		out = append(out, value)

		r.skipSpace()
		if r.peek() == ',' {
			r.pos++
			continue
		}
		if r.peek() == ']' {
			r.pos++
			return out, nil
		}
		return nil, fmt.Errorf("line %d: expected ',' or ']' in a flow list", r.number)
	}
}

// readQuoted reads a single- or double-quoted scalar and returns it with
// the rest of the text.
func readQuoted(text string, number int) (string, string, error) {
	quote := text[0]
	var b strings.Builder
	escaped := false
	for i := 1; i < len(text); i++ {
		c := text[i]
		if escaped {
			switch c {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '"', '\'', '\\':
				b.WriteByte(c)
			default:
				b.WriteByte('\\')
				b.WriteByte(c)
			}
			escaped = false
			continue
		}
		if quote == '"' && c == '\\' {
			escaped = true
			continue
		}
		if c == quote {
			if quote == '\'' && i+1 < len(text) && text[i+1] == '\'' {
				// '' is an escaped single quote.
				b.WriteByte('\'')
				i++
				continue
			}
			return b.String(), text[i+1:], nil
		}
		b.WriteByte(c)
	}
	return "", "", fmt.Errorf("line %d: a quoted value is not closed", number)
}
