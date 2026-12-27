package internal

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/yorukot/superfile/src/internal/common"
	"github.com/yorukot/superfile/src/internal/ui/filepanel"
)

const maxVimCount = 99_999

// vimState is a half-typed Vim command, like the "2d3" of "2d3j".
type vimState struct {
	count   int    // number typed so far, 0 if none
	op      string // key of the operator that waits for a motion, like "d"
	opCount int    // number typed before the operator
	g       bool   // first g of gg
}

// handleVimKey handles counts, operators and motions in the focused file panel.
// It returns false if the key means something else. A resulting command goes to cmd.
func (m *model) handleVimKey(key string, cmd *tea.Cmd) bool {
	state := m.vim
	m.vim = vimState{}
	if m.focusPanel != nonePanelFocus {
		return false
	}
	panel := m.getFocusedFilePanel()

	if key == "esc" {
		return state != (vimState{}) || m.vimEscape(panel)
	}
	if isCountDigit(key, state) {
		state.count = min(state.count*10+int(key[0]-'0'), maxVimCount) //nolint:mnd // decimal digits
		m.vim = state
		return true
	}
	if key == "g" && slices.Contains(common.Hotkeys.GoToTop, "gg") {
		if !state.g {
			state.g = true
			m.vim = state
			return true
		}
		key = "gg"
	} else if state.g {
		return true
	}

	if state.op != "" {
		*cmd = m.runVimOperator(panel, state, key)
		return true
	}
	if panel.PanelMode == filepanel.BrowserMode {
		if isVimOperator(key) {
			m.vim = vimState{op: key, opCount: state.count}
			return true
		}
		if state.count > 1 && actsOnItems(key) {
			*cmd = m.runOnRange(panel, key, panel.GetCursor()+state.count-1)
			return true
		}
	}

	// A single step keeps its usual behaviour of wrapping around at the ends
	isStep := slices.Contains(common.Hotkeys.ListUp, key) || slices.Contains(common.Hotkeys.ListDown, key)
	if isStep && state.count == 0 {
		return false
	}
	target, isMotion := vimTarget(panel, key, state.count)
	if isMotion {
		panel.MoveTo(target)
	}
	return isMotion
}

func isCountDigit(key string, state vimState) bool {
	return len(key) == 1 && !state.g && (key >= "1" && key <= "9" || key == "0" && state.count > 0)
}

// isVimOperator tells whether key waits for a motion. Only single letters do,
// so that delete or ctrl+c still act at once.
func isVimOperator(key string) bool {
	return len(key) == 1 &&
		(slices.Contains(common.Hotkeys.DeleteItems, key) || slices.Contains(common.Hotkeys.CopyItems, key))
}

func actsOnItems(key string) bool {
	return slices.Contains(common.Hotkeys.DeleteItems, key) ||
		slices.Contains(common.Hotkeys.PermanentlyDeleteItems, key) ||
		slices.Contains(common.Hotkeys.CopyItems, key) ||
		slices.Contains(common.Hotkeys.CutItems, key)
}

// vimEscape leaves select mode or clears the search. It returns false if there was nothing to leave.
func (m *model) vimEscape(panel *filepanel.Model) bool {
	switch {
	case panel.PanelMode == filepanel.SelectMode:
		panel.LeaveSelectMode()
	case panel.SearchBar.Value() != "":
		// Stay on the same item once the full list is back
		panel.TargetFile = panel.GetFocusedItem().Name
		m.cancelSearch()
		m.fileModel.UpdateFilePanelsIfNeeded(true)
	default:
		return false
	}
	return true
}

// runVimOperator runs the waiting operator over the motion in key. Any other key cancels it.
func (m *model) runVimOperator(panel *filepanel.Model, state vimState, key string) tea.Cmd {
	count := state.count
	if state.opCount > 0 {
		count = min(max(1, count)*state.opCount, maxVimCount)
	}
	if key == state.op {
		if count <= 1 {
			return m.filePanelNormalModeKey(key)
		}
		return m.runOnRange(panel, key, panel.GetCursor()+count-1)
	}
	target, isMotion := vimTarget(panel, key, count)
	if !isMotion {
		return nil
	}
	return m.runOnRange(panel, state.op, target)
}

// runOnRange selects everything from the cursor to target and presses key on it.
func (m *model) runOnRange(panel *filepanel.Model, key string, target int) tea.Cmd {
	if panel.Empty() {
		return nil
	}
	panel.ToggleVisual()
	panel.MoveTo(target)
	return m.filePanelSelectModeKey(key)
}

// vimTarget returns the item index a motion leads to. The index can be out of range.
// count is 0 if none was typed.
func vimTarget(panel *filepanel.Model, key string, count int) (int, bool) {
	hotkeys := &common.Hotkeys
	steps := max(1, count)
	cursor := panel.GetCursor()
	total := max(1, panel.ElemCount())
	page := panel.PageScrollSize()
	halfPage := max(1, page/2) //nolint:mnd // half
	top := panel.GetRenderIndex()
	bottom := min(top+panel.PanelElementHeight(), total) - 1
	isSearching := panel.SearchBar.Value() != ""

	switch {
	case slices.Contains(hotkeys.ListDown, key):
		return cursor + steps, true
	case slices.Contains(hotkeys.ListUp, key):
		return cursor - steps, true
	case slices.Contains(hotkeys.HalfPageDown, key):
		return cursor + steps*halfPage, true
	case slices.Contains(hotkeys.HalfPageUp, key):
		return cursor - steps*halfPage, true
	case slices.Contains(hotkeys.PageDown, key):
		return cursor + steps*page, true
	case slices.Contains(hotkeys.PageUp, key):
		return cursor - steps*page, true
	case slices.Contains(hotkeys.GoToTop, key):
		return steps - 1, true
	case slices.Contains(hotkeys.GoToBottom, key):
		if count > 0 {
			return count - 1, true
		}
		return total - 1, true
	case slices.Contains(hotkeys.ScreenTop, key):
		return min(top+steps-1, bottom), true
	case slices.Contains(hotkeys.ScreenMiddle, key):
		return (top + bottom) / 2, true //nolint:mnd // middle
	case slices.Contains(hotkeys.ScreenBottom, key):
		return max(bottom-steps+1, top), true
	// The search hides everything else, so the next match is the next item
	case isSearching && slices.Contains(hotkeys.NextMatch, key):
		return (cursor + steps) % total, true
	case isSearching && slices.Contains(hotkeys.PreviousMatch, key):
		return (cursor - steps%total + total) % total, true
	}
	return 0, false
}
