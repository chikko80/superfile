package internal

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yorukot/superfile/src/internal/common"
	"github.com/yorukot/superfile/src/pkg/utils"
)

// vimUndoTestModel opens a folder with six files. Their names are unique in the trash.
// The returned function lists the numbers of the files that are left.
func vimUndoTestModel(t *testing.T) (*model, string, func() []string) {
	t.Helper()
	dir := undoTestDir(t)
	for i := range 6 {
		utils.SetupFiles(t, filepath.Join(dir, fmt.Sprintf("%s-f%d", filepath.Base(dir), i)))
	}
	list := func() []string {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if !entry.IsDir() {
				names = append(names, entry.Name()[len(entry.Name())-1:])
			}
		}
		return names
	}
	return defaultTestModel(dir), dir, list
}

func TestUndoOfVimOperators(t *testing.T) {
	t.Cleanup(func() {
		common.Config.VimMotions = false
		require.NoError(t, common.PopulateHotkeyFromFile(filepath.Join("..", "superfile_config", defaultHotkeys)))
	})
	common.Config.VimMotions = true
	require.NoError(t, common.PopulateHotkeyFromFile(filepath.Join("..", "superfile_config", vimHotkeys)))

	press := func(m *model, keys ...string) {
		for _, key := range keys {
			pressKey(m, key)
		}
	}
	all := []string{"0", "1", "2", "3", "4", "5"}

	for _, tt := range []struct {
		name string
		keys []string
		left []string
	}{
		{"dd", []string{"d", "d"}, all[1:]},
		{"d2j", []string{"d", "2", "j"}, all[3:]},
		{"3dd", []string{"3", "d", "d"}, all[3:]},
		{"dG", []string{"j", "j", "d", "G"}, all[:2]},
		{"V2jd", []string{"V", "2", "j", "d"}, all[3:]},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, _, list := vimUndoTestModel(t)
			skipIfTrashHidesPaths(t, m)
			press(m, tt.keys...)
			require.True(t, m.notifyModel.IsOpen())
			runOperation(t, m, pressKey(m, "enter"))
			require.Equal(t, tt.left, list())
			assertNothingSelected(t, m)

			// A second delete right after it must be possible, and undo goes back one by one
			press(m, "g", "g", "d", "d")
			runOperation(t, m, pressKey(m, "enter"))
			require.Equal(t, tt.left[1:], list())
			runOperation(t, m, pressKey(m, "u"))
			require.Equal(t, tt.left, list())
			runOperation(t, m, pressKey(m, "u"))
			require.Equal(t, all, list())
			assert.Equal(t, len(all), m.getFocusedFilePanel().ElemCount())
			runOperation(t, m, pressKey(m, "ctrl+r"))
			require.Equal(t, tt.left, list())
			assertNothingSelected(t, m)
		})
	}

	for _, tt := range []struct {
		name   string
		keys   []string
		pasted int
		cut    bool
	}{
		{"yy", []string{"y", "y"}, 1, false},
		{"y2j", []string{"y", "2", "j"}, 3, false},
		{"x", []string{"x"}, 1, true},
		{"3x", []string{"3", "x"}, 3, true},
	} {
		t.Run(tt.name+" and p", func(t *testing.T) {
			m, dir, list := vimUndoTestModel(t)
			skipIfTrashHidesPaths(t, m)
			target := filepath.Join(dir, "target")
			utils.SetupDirectories(t, target)
			press(m, tt.keys...)
			assertNothingSelected(t, m)
			require.NoError(t, m.updateCurrentFilePanelDir(target))

			check := func(done bool) {
				t.Helper()
				entries, err := os.ReadDir(target)
				require.NoError(t, err)
				if !done {
					require.Empty(t, entries)
					require.Equal(t, all, list())
					return
				}
				require.Len(t, entries, tt.pasted)
				if tt.cut {
					require.Equal(t, all[tt.pasted:], list())
				} else {
					require.Equal(t, all, list())
				}
			}
			runOperation(t, m, pressKey(m, "p"))
			check(true)
			runOperation(t, m, pressKey(m, "u"))
			check(false)
			runOperation(t, m, pressKey(m, "ctrl+r"))
			check(true)
		})
	}
}
