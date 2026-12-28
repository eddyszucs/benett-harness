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

// TestANSIStdinTranscodeUsesTheSystemCodePage checks, on the CP1252 locale,
// that a representable non-ASCII character becomes its single codepage byte
// and that a character the codepage cannot represent becomes '?'.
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

	got = reader.transcode(utf16.Encode([]rune("日本😀")))
	for _, b := range got {
		if b != '?' {
			t.Errorf("transcode(日本😀) = %x, want only '?' replacement bytes", got)
			break
		}
	}
	if len(got) == 0 {
		t.Error("transcode(日本😀) dropped the unrepresentable runes, want replacement bytes")
	}
}
