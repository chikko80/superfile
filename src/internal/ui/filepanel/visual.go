package filepanel

// ToggleVisual enters select mode with a range that starts at the cursor,
// like v in Vim, or leaves select mode.
func (m *Model) ToggleVisual() {
	m.ChangeFilePanelMode()
	if m.PanelMode == SelectMode && !m.Empty() {
		m.visualAnchor = m.GetFocusedItem().Location
		m.extendVisual()
	}
}

// VisualActive tells whether cursor movement currently changes the selection.
func (m *Model) VisualActive() bool {
	return m.visualAnchor != ""
}

// FreezeVisual keeps the selected range, but the cursor moves freely again.
// It returns false if there was no range.
func (m *Model) FreezeVisual() bool {
	wasActive := m.VisualActive()
	m.visualAnchor = ""
	return wasActive
}

// LeaveSelectMode drops the selection and returns to browser mode.
func (m *Model) LeaveSelectMode() {
	m.visualAnchor = ""
	m.ResetSelected()
	m.PanelMode = BrowserMode
}

// MoveToVisualStart puts the cursor on the first item of the range,
// where Vim leaves it after y or d.
func (m *Model) MoveToVisualStart() {
	if anchor := m.FindElementIndexByLocation(m.visualAnchor); anchor != -1 && anchor < m.cursor {
		m.scrollToCursor(anchor)
	}
}

func (m *Model) extendVisual() {
	if !m.VisualActive() {
		return
	}
	anchor := m.FindElementIndexByLocation(m.visualAnchor)
	if anchor == -1 {
		// The first item is gone, so start over from here
		anchor = m.cursor
		m.visualAnchor = m.GetFocusedItem().Location
	}
	m.ResetSelected()
	for i := min(anchor, m.cursor); i <= max(anchor, m.cursor); i++ {
		m.SetSelected(m.element[i].Location)
	}
}
