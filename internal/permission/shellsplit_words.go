package permission

// The word builder of the shell scanner: how bytes become
// words, quotes and substitutions attached, per segment.

import (
	"strings"
)

// shellWord is one top-level word of a segment, as seen by the scanner.
type shellWord struct {
	// raw is the logical word text with quoting resolved: quote characters
	// are stripped and escapes applied.
	raw string
	// source is the word as written, quote characters and escapes included,
	// used to scan executor arguments regardless of quote state.
	source            string
	hasSub            bool
	hasDollar         bool
	hasCmdVar         bool
	hasLiteralOutside bool
	hasQuote          bool
}

// shellSegmentBuilder accumulates the text of one segment and its top-level
// words with the per-word expansion and quoting flags the policy needs.
type shellSegmentBuilder struct {
	text     strings.Builder
	cmdStyle bool

	words []shellWord

	curRaw    strings.Builder
	curSource strings.Builder
	// pendingSource buffers escape bytes seen before a word starts
	// (a leading `\` or `^`): they belong to the word that follows,
	// and WordSources must stay byte-faithful to the input so a
	// redirect scan sees `\\>` and `^^>` as written.
	pendingSource    strings.Builder
	curSub           bool
	curDollar        bool
	curDollarName    bool
	curDollarHadName bool
	curBrace         int
	curCmdVarSpan    bool
	curLiteral       bool
	curQuote         bool
	curOpen          bool
}

// char appends a literal byte to the segment text and to the current word.
func (b *shellSegmentBuilder) char(c byte) {
	b.text.WriteByte(c)
	b.startWord()
	b.curRaw.WriteByte(c)
	b.curSource.WriteByte(c)
	b.noteWordByte(c)
}

// noteWordByte updates the word's expansion and literal tracking for one
// logical byte.
func (b *shellSegmentBuilder) noteWordByte(c byte) {
	if b.curBrace > 0 {
		switch c {
		case '{':
			b.curBrace++
		case '}':
			b.curBrace--
			if b.curBrace == 0 {
				b.curDollarName = false
				b.curDollarHadName = false
			}
		}
		return
	}
	if b.curDollarName {
		switch {
		case b.curDollarHadName && isShellNameChar(c, false):
			return
		case !b.curDollarHadName && isShellNameChar(c, true):
			b.curDollarHadName = true
			return
		case !b.curDollarHadName && c >= '0' && c <= '9':
			b.curDollarName = false
			return
		case !b.curDollarHadName && strings.IndexByte("?$!#@*-", c) >= 0:
			b.curDollarName = false
			return
		case !b.curDollarHadName && c == '{':
			b.curDollarName = false
			b.curBrace = 1
			return
		}
		b.curDollarName = false
		b.curDollarHadName = false
	}
	if b.cmdStyle {
		if b.curCmdVarSpan {
			if c == '%' {
				b.curCmdVarSpan = false
			}
			return
		}
		if c == '%' {
			b.curCmdVarSpan = true
			return
		}
	}
	b.curLiteral = true
}

// rawByte appends a byte to the segment text only (quoting and escaping
// punctuation that is not part of the word's value). It is kept in the raw
// source of an open word for the executor argument scan; before a word
// starts it is buffered and flushed into that word's source when the
// word opens, so a leading escape is never lost.
func (b *shellSegmentBuilder) rawByte(c byte) {
	b.text.WriteByte(c)
	if b.curOpen {
		b.curSource.WriteByte(c)
	} else {
		b.pendingSource.WriteByte(c)
	}
}

// quote appends a quote character to the text only; a quote starts a word
// even when it is empty and marks the word as quoted.
func (b *shellSegmentBuilder) quote(c byte) {
	b.text.WriteByte(c)
	b.startWord()
	b.curSource.WriteByte(c)
	b.curQuote = true
	b.curDollarName = false
	b.curDollarHadName = false
}

// space appends an unquoted top-level whitespace byte to the text and ends
// the current word.
func (b *shellSegmentBuilder) space(c byte) {
	b.text.WriteByte(c)
	b.endWord()
}

// dollar appends a '$' that is a parameter expansion (outside single quotes)
// to the text and the current word, and marks the word as carrying an
// unexpanded dollar.
func (b *shellSegmentBuilder) dollar(c byte) {
	b.text.WriteByte(c)
	b.startWord()
	b.curRaw.WriteByte(c)
	b.curSource.WriteByte(c)
	b.curDollar = true
	b.curDollarName = true
	b.curDollarHadName = false
}

// substitution appends the raw text of a substitution, attached to the
// current word, and marks the word as bearing a substitution.
func (b *shellSegmentBuilder) substitution(raw string) {
	b.text.WriteString(raw)
	b.startWord()
	b.curRaw.WriteString(raw)
	b.curSource.WriteString(raw)
	b.curSub = true
	b.curDollarName = false
	b.curDollarHadName = false
}

// arithmetic appends the raw text of an arithmetic expansion; it is not a
// command substitution and does not mark an unexpanded dollar.
func (b *shellSegmentBuilder) arithmetic(raw string) {
	b.text.WriteString(raw)
	b.startWord()
	b.curRaw.WriteString(raw)
	b.curSource.WriteString(raw)
	b.curDollarName = false
	b.curDollarHadName = false
}

func (b *shellSegmentBuilder) startWord() {
	if b.pendingSource.Len() > 0 {
		b.curSource.WriteString(b.pendingSource.String())
		b.pendingSource.Reset()
	}
	b.curOpen = true
}

func (b *shellSegmentBuilder) endWord() {
	if !b.curOpen {
		return
	}
	raw := b.curRaw.String()
	b.words = append(b.words, shellWord{
		raw:               raw,
		source:            b.curSource.String(),
		hasSub:            b.curSub,
		hasDollar:         b.curDollar,
		hasCmdVar:         b.cmdStyle && hasCmdVarExpansion(raw),
		hasLiteralOutside: b.curLiteral,
		hasQuote:          b.curQuote,
	})
	b.curRaw.Reset()
	b.curSource.Reset()
	b.pendingSource.Reset()
	b.curSub = false
	b.curDollar = false
	b.curDollarName = false
	b.curDollarHadName = false
	b.curBrace = 0
	b.curCmdVarSpan = false
	b.curLiteral = false
	b.curQuote = false
	b.curOpen = false
}
