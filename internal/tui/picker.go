// Helpers shared by the list pickers of the interface.

package tui

// pickerRows is how many choice rows a picker modal shows at once.
func (m *model) pickerRows() int {
	return bodyHeight(m.availableHeight(), 11)
}

// adjustPickerScroll moves the window so the selection stays visible.
func adjustPickerScroll(selected, scroll, rows, total int) int {
	if selected < scroll {
		scroll = selected
	}
	if selected >= scroll+rows {
		scroll = selected - rows + 1
	}
	if maxScroll := total - rows; scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	return scroll
}
