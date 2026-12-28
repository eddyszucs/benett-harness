//go:build windows

package tui

import (
	"bytes"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// TestRawConsoleModeClearsQuickEditAndEnablesExtendedFlags pins the bit mask
// of the raw console session: the input flags are cleared, QuickEdit is
// cleared with the extended flags enabled, VT input is set and unrelated bits
// survive.
func TestRawConsoleModeClearsQuickEditAndEnablesExtendedFlags(t *testing.T) {
	mode := uint32(windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT |
		windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_OUTPUT |
		windows.ENABLE_QUICK_EDIT_MODE | windows.ENABLE_INSERT_MODE)

	got := rawConsoleMode(mode)

	for _, bit := range []uint32{
		windows.ENABLE_ECHO_INPUT,
		windows.ENABLE_PROCESSED_INPUT,
		windows.ENABLE_LINE_INPUT,
		windows.ENABLE_PROCESSED_OUTPUT,
		windows.ENABLE_QUICK_EDIT_MODE,
	} {
		if got&bit != 0 {
			t.Errorf("raw mode %#x keeps bit %#x, want it cleared", got, bit)
		}
	}
	for _, bit := range []uint32{
		windows.ENABLE_VIRTUAL_TERMINAL_INPUT,
		windows.ENABLE_EXTENDED_FLAGS,
	} {
		if got&bit == 0 {
			t.Errorf("raw mode %#x lacks bit %#x, want it set", got, bit)
		}
	}
	if got&windows.ENABLE_INSERT_MODE == 0 {
		t.Errorf("raw mode %#x lost the unrelated insert-mode bit", got)
	}
}

// TestANSIStdinTranscodeKeepsASCII checks that pure ASCII console input
// passes through byte for byte.
func TestANSIStdinTranscodeKeepsASCII(t *testing.T) {
	units := utf16.Encode([]rune("hello\r\n\x1b[A"))
	want := []byte("hello\r\n\x1b[A")
	reader := &ansiStdin{}
	got := reader.transcode(units)
	if !bytes.Equal(got, want) {
		t.Errorf("transcode(% x) = % x, want the identical bytes", units, got)
	}
	if len(reader.pending) != 0 {
		t.Errorf("pending = % x, want none for ASCII", reader.pending)
	}
}

// TestANSIStdinTranscodeBuffersSplitUTF16 checks that UTF-16 input split
// across console reads — including a surrogate pair cut in half — produces
// the same codepage bytes as one whole chunk.
func TestANSIStdinTranscodeBuffersSplitUTF16(t *testing.T) {
	input := utf16.Encode([]rune("café 日本 😀 end"))

	whole := &ansiStdin{}
	want := whole.transcode(input)

	// Feed one code unit at a time; the surrogate pair of the emoji splits.
	unitByUnit := &ansiStdin{}
	var got []byte
	for i := range input {
		got = append(got, unitByUnit.transcode(input[i:i+1])...)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("unit-by-unit transcode = %x, want %x", got, want)
	}

	// Split at every possible code-unit boundary.
	for cut := 1; cut < len(input); cut++ {
		reader := &ansiStdin{}
		var out []byte
		out = append(out, reader.transcode(input[:cut])...)
		out = append(out, reader.transcode(input[cut:])...)
		if !bytes.Equal(out, want) {
			t.Errorf("split at %d transcode = %x, want %x", cut, out, want)
		}
	}
}

// TestEncodeRuneSBCS pins the single-byte encoding: Latin-1 runes round-trip
// through go-localereader's Latin-1 fallback, ASCII stays itself, and
// everything above U+00FF becomes '?' because the locale reader would decode
// the code page's own byte as a C1 control or the wrong rune.
func TestEncodeRuneSBCS(t *testing.T) {
	tests := []struct {
		name string
		cp   uint32
		in   string
		want []byte
	}{
		{name: "cp1252 ascii and latin-1", cp: 1252, in: "café", want: []byte{'c', 'a', 'f', 0xE9}},
		{name: "cp1252 latin-1 high", cp: 1252, in: "ÿ", want: []byte{0xFF}},
		{name: "cp1252 smart quotes", cp: 1252, in: "“smart”", want: []byte("?smart?")},
		{name: "cp1252 euro", cp: 1252, in: "€", want: []byte{'?'}},
		{name: "cp1252 cyrillic", cp: 1252, in: "Привет", want: []byte("??????")},
		{name: "cp1252 emoji", cp: 1252, in: "😀", want: []byte{'?'}},
		{name: "cp1252 cjk", cp: 1252, in: "日本", want: []byte("??")},
		{name: "utf-8 locale stays latin-1", cp: 65001, in: "café 日本 😀", want: []byte{'c', 'a', 'f', 0xE9, ' ', '?', '?', ' ', '?'}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []byte
			for _, r := range tt.in {
				got = append(got, encodeRune(r, tt.cp, false)...)
			}
			if !bytes.Equal(got, tt.want) {
				t.Errorf("encodeRune(%q, cp=%d, dbcs=false) = % x, want % x", tt.in, tt.cp, got, tt.want)
			}
		})
	}
}

// TestEncodeRuneDBCS pins the double-byte encoding on CP932: characters the
// code page encodes as a two-byte character round-trip unchanged, while a
// single-byte result (halfwidth katakana, which the locale reader would
// decode as Latin-1), an unrepresentable rune with no best fit (emoji,
// accented Latin-1) and anything the API rejects become '?'.
func TestEncodeRuneDBCS(t *testing.T) {
	tests := []struct {
		name string
		cp   uint32
		in   string
		want []byte
	}{
		{name: "cp932 kanji pairs", cp: 932, in: "日本", want: []byte{0x93, 0xFA, 0x96, 0x7B}},
		{name: "cp932 mapped punctuation pairs", cp: 932, in: "“”", want: []byte{0x81, 0x67, 0x81, 0x68}},
		{name: "cp932 halfwidth katakana", cp: 932, in: "ｱ", want: []byte{'?'}},
		{name: "cp932 unrepresentable latin-1", cp: 932, in: "é", want: []byte{'?'}},
		{name: "cp932 emoji becomes one question mark", cp: 932, in: "😀", want: []byte{'?'}},
		{name: "cp932 ascii passes through", cp: 932, in: "a1", want: []byte("a1")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []byte
			for _, r := range tt.in {
				got = append(got, encodeRune(r, tt.cp, true)...)
			}
			if !bytes.Equal(got, tt.want) {
				t.Errorf("encodeRune(%q, cp=%d, dbcs=true) = % x, want % x", tt.in, tt.cp, got, tt.want)
			}
		})
	}
}

// TestANSIStdinTranscodeUsesTheSystemCodePage checks, on the CP1252 locale,
// that a Latin-1 rune becomes its own byte while a rune the locale reader
// could not decode — smart quotes, the euro sign, Cyrillic, CJK, emoji —
// becomes '?'.
func TestANSIStdinTranscodeUsesTheSystemCodePage(t *testing.T) {
	if windows.GetACP() != 1252 {
		t.Skipf("system ANSI code page is %d, want 1252 for the fixed-byte check", windows.GetACP())
	}
	reader := &ansiStdin{}
	got := reader.transcode(utf16.Encode([]rune("café")))
	want := []byte{'c', 'a', 'f', 0xE9}
	if !bytes.Equal(got, want) {
		t.Errorf("transcode(café) = %x, want %x", got, want)
	}

	got = reader.transcode(utf16.Encode([]rune("“smart” €")))
	want = []byte("?smart? ?")
	if !bytes.Equal(got, want) {
		t.Errorf("transcode(“smart” €) = %x, want %x", got, want)
	}

	got = reader.transcode(utf16.Encode([]rune("Привет")))
	want = []byte("??????")
	if !bytes.Equal(got, want) {
		t.Errorf("transcode(Привет) = %x, want %x", got, want)
	}

	got = reader.transcode(utf16.Encode([]rune("日本😀")))
	want = []byte("???")
	if !bytes.Equal(got, want) {
		t.Errorf("transcode(日本😀) = %x, want %x", got, want)
	}
}

// TestANSIStdinTranscodeUsesForcedLocale checks that transcode routes
// non-ASCII runes through the code page and double-byte decision of the
// reader's locale.
func TestANSIStdinTranscodeUsesForcedLocale(t *testing.T) {
	reader := &ansiStdin{locale: acpLocale{cp: 932, dbcs: true}}
	got := reader.transcode(utf16.Encode([]rune("日本ｱ😀")))
	want := []byte{0x93, 0xFA, 0x96, 0x7B, '?', '?'}
	if !bytes.Equal(got, want) {
		t.Errorf("transcode(日本ｱ😀) = % x, want % x", got, want)
	}
}
