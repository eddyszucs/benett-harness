//go:build windows

package tui

import (
	"testing"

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
