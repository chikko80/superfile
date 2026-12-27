package internal

import (
	"fmt"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yorukot/superfile/src/internal/common"
	"github.com/yorukot/superfile/src/internal/ui/filepanel"
	"github.com/yorukot/superfile/src/pkg/utils"
)

const vimTestFiles = 100

func vimTestModel(t *testing.T) *model {
	t.Helper()
	dir := t.TempDir()
	files := make([]string, vimTestFiles)
	for i := range files {
		files[i] = filepath.Join(dir, fmt.Sprintf("f%02d.txt", i))
	}
	utils.SetupFiles(t, files...)
	m := defaultTestModel(dir)
	TeaUpdate(m, nil)
	require.Equal(t, vimTestFiles, m.getFocusedFilePanel().ElemCount())
	return m
}

func typeVim(m *model, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, key := range keys {
		switch key {
		case "esc":
			cmd = TeaUpdate(m, tea.KeyPressMsg{Code: tea.KeyEsc})
		case "enter":
			cmd = TeaUpdate(m, tea.KeyPressMsg{Code: tea.KeyEnter})
		case "ctrl+d", "ctrl+u", "ctrl+f", "ctrl+b":
			cmd = TeaUpdate(m, tea.KeyPressMsg{Code: rune(key[len(key)-1]), Mod: tea.ModCtrl})
		default:
			cmd = TeaUpdate(m, utils.TeaRuneKeyMsg(key))
		}
	}
	return cmd
}

func TestVimMotions(t *testing.T) {
	last := vimTestFiles - 1
	page := vimTestModel(t).getFocusedFilePanel().PageScrollSize()
	require.Greater(t, page, 4)
	require.Less(t, page, vimTestFiles/2)

	testdata := []struct {
		name     string
		start    int
		keys     []string
		expected int
	}{
		{"G", 0, []string{"G"}, last},
		{"gg", 20, []string{"g", "g"}, 0},
		{"5G", 0, []string{"5", "G"}, 4},
		{"5gg", 20, []string{"5", "g", "g"}, 4},
		{"count", 0, []string{"1", "0", "j"}, 10},
		{"count up", 20, []string{"3", "k"}, 17},
		{"count does not wrap", 1, []string{"5", "k"}, 0},
		{"huge count", 1, []string{"9", "9", "9", "9", "9", "9", "9", "j"}, last},
		{"plain k still wraps", 0, []string{"k"}, last},
		{"esc drops the count", 0, []string{"5", "esc", "j"}, 1},
		{"unknown g command", 5, []string{"g", "j"}, 5},
		{"half page", 0, []string{"ctrl+d"}, page / 2},
		{"half page up", 60, []string{"ctrl+u"}, 60 - page/2},
		{"page", 0, []string{"ctrl+f"}, page},
		{"page up", 60, []string{"ctrl+b"}, 60 - page},
		{"H", 60, []string{"H"}, 60 - page + 1},
		{"L", 0, []string{"L"}, page - 1},
		{"M", 0, []string{"M"}, (page - 1) / 2},
		{"operator with unknown key does nothing", 5, []string{"d", "z"}, 5},
	}
	for _, tt := range testdata {
		t.Run(tt.name, func(t *testing.T) {
			m := vimTestModel(t)
			panel := m.getFocusedFilePanel()
			panel.SetCursorPosition(tt.start)
			typeVim(m, tt.keys...)
			assert.Equal(t, tt.expected, panel.GetCursor())
			assert.Equal(t, vimState{}, m.vim)
			assert.False(t, m.zoxideModal.IsOpen())
		})
	}
}

func TestVimYankRanges(t *testing.T) {
	testdata := []struct {
		name        string
		start       int
		keys        []string
		first, last int
	}{
		{"yy", 3, []string{"y", "y"}, 3, 3},
		{"3yy", 3, []string{"3", "y", "y"}, 3, 5},
		{"y3y", 3, []string{"y", "3", "y"}, 3, 5},
		{"yj", 3, []string{"y", "j"}, 3, 4},
		{"2y3j", 3, []string{"2", "y", "3", "j"}, 3, 9},
		{"y2k", 3, []string{"y", "2", "k"}, 1, 3},
		{"yG", 95, []string{"y", "G"}, 95, 99},
		{"ygg", 3, []string{"y", "g", "g"}, 0, 3},
		{"3yy at the end", 98, []string{"3", "y", "y"}, 98, 99},
		{"3x", 3, []string{"3", "x"}, 3, 5},
		{"visual j", 3, []string{"V", "j", "j", "y"}, 3, 5},
		{"visual shrinks", 3, []string{"v", "3", "j", "k", "y"}, 3, 5},
		{"visual k over the start", 3, []string{"v", "j", "k", "k", "y"}, 2, 3},
		{"visual G", 95, []string{"v", "G", "y"}, 95, 99},
		{"visual does not wrap", 1, []string{"v", "k", "k", "k", "y"}, 0, 1},
		{"visual J", 3, []string{"v", "J", "J", "y"}, 3, 5},
	}
	for _, tt := range testdata {
		t.Run(tt.name, func(t *testing.T) {
			m := vimTestModel(t)
			panel := m.getFocusedFilePanel()
			panel.SetCursorPosition(tt.start)
			typeVim(m, tt.keys...)
			var expected []string
			for i := tt.first; i <= tt.last; i++ {
				expected = append(expected, panel.GetElementAtIdx(i).Location)
			}
			assert.Equal(t, expected, m.clipboard.GetItems())
			assert.Equal(t, tt.first, panel.GetCursor())
			assert.Equal(t, filepanel.BrowserMode, panel.PanelMode)
			assert.Zero(t, panel.SelectedCount())
		})
	}
}

func TestVimVisualKeepsSinglePicks(t *testing.T) {
	m := vimTestModel(t)
	panel := m.getFocusedFilePanel()
	// Mark 0-1, end the range with enter, then add item 3 on its own
	typeVim(m, "v", "j", "enter", "j", "j", "enter")
	assert.Equal(t, []string{panel.GetElementAtIdx(0).Location, panel.GetElementAtIdx(1).Location,
		panel.GetElementAtIdx(3).Location}, panel.GetSelectedLocationsSortedAsVisible())

	// A selection must not survive a change of folder, where it would be invisible
	require.NoError(t, m.updateCurrentFilePanelDir(t.TempDir()))
	assert.Zero(t, panel.SelectedCount())
	assert.Equal(t, filepanel.BrowserMode, panel.PanelMode)
}

func TestVimEscapeOrder(t *testing.T) {
	m := vimTestModel(t)
	panel := m.getFocusedFilePanel()
	require.Contains(t, common.Hotkeys.Quit, "esc")

	typeVim(m, "/", "3", "enter")
	TeaUpdate(m, nil)
	require.Less(t, panel.ElemCount(), vimTestFiles)
	typeVim(m, "n", "n", "N")
	assert.Equal(t, 1, panel.GetCursor())
	assert.Equal(t, 1, m.fileModel.PanelCount(), "n must not open a panel during a search")
	name := panel.GetFocusedItem().Name

	typeVim(m, "v", "3", "esc")
	assert.Equal(t, filepanel.SelectMode, panel.PanelMode, "first esc drops the count")
	typeVim(m, "esc")
	assert.Equal(t, filepanel.BrowserMode, panel.PanelMode, "second esc leaves visual mode")
	assert.NotEmpty(t, panel.SearchBar.Value())
	typeVim(m, "esc")
	assert.Empty(t, panel.SearchBar.Value(), "third esc clears the search")
	TeaUpdate(m, nil)
	assert.Equal(t, vimTestFiles, panel.ElemCount())
	assert.Equal(t, name, panel.GetFocusedItem().Name)
	assert.Equal(t, notQuitting, m.modelQuitState)
	assert.True(t, IsTeaQuit(typeVim(m, "esc")), "last esc quits")
}
