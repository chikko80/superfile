package internal

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yorukot/superfile/src/pkg/utils"
)

// These tests use the real Trash on macOS. Each one takes its files out again.
func undoTestProg(t *testing.T, dir string) (*TeaProg, func(keys ...string)) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	m := defaultTestModel(dir)
	if !m.hasTrash {
		t.Skip("no trash here")
	}
	p := NewTestTeaProgWithEventLoop(t, m)
	return p, func(keys ...string) {
		for _, key := range keys {
			switch key {
			case "enter":
				p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
			case "ctrl+r":
				p.Send(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
			default:
				p.SendKey(key)
			}
		}
	}
}

func eventually(t *testing.T, condition func() bool, message string) {
	t.Helper()
	require.Eventually(t, condition, 5*DefaultTestTimeout, DefaultTestTick, message)
}

func hasContent(path, content string) func() bool {
	return func() bool {
		data, err := os.ReadFile(path)
		return err == nil && string(data) == content
	}
}

func isGone(path string) func() bool {
	return func() bool {
		_, err := os.Lstat(path)
		return os.IsNotExist(err)
	}
}

// settled waits until the last operation is recorded
func settled(m *model) func() bool {
	return func() bool { return !m.history.hasPending() && !m.history.isBusy() }
}

func historyLen(m *model, undo, redo int) func() bool {
	return func() bool {
		m.history.mu.Lock()
		defer m.history.mu.Unlock()
		return !m.history.busy && m.history.pending == 0 && len(m.history.undo) == undo && len(m.history.redo) == redo
	}
}

func TestUndoDelete(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	require.NoError(t, os.WriteFile(a, []byte("A"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("B"), 0o644))
	p, press := undoTestProg(t, dir)

	press("2", "d", "d")
	eventually(t, func() bool { return p.getModel().notifyModel.IsOpen() }, "delete asks first")
	press("enter")
	eventually(t, isGone(a), "a is deleted")
	eventually(t, isGone(b), "b is deleted")
	eventually(t, historyLen(p.getModel(), 1, 0), "recorded")
	press("u")
	eventually(t, hasContent(a, "A"), "a is back")
	eventually(t, hasContent(b, "B"), "b is back")
	eventually(t, historyLen(p.getModel(), 0, 1), "can be redone")
	press("ctrl+r")
	eventually(t, isGone(a), "a is deleted again")
	eventually(t, isGone(b), "b is deleted again")
	eventually(t, historyLen(p.getModel(), 1, 0), "can be undone again")
	press("u")
	eventually(t, hasContent(a, "A"), "a is back again")
	eventually(t, hasContent(b, "B"), "b is back again")
	eventually(t, settled(p.getModel()), "done")
}

func TestUndoCreateInNewFolders(t *testing.T) {
	dir := t.TempDir()
	p, press := undoTestProg(t, dir)
	created := filepath.Join(dir, "x", "y", "new.txt")

	press("a", "x/y/new.txt", "enter")
	eventually(t, historyLen(p.getModel(), 1, 0), "recorded")
	require.FileExists(t, created)
	press("u")
	eventually(t, isGone(filepath.Join(dir, "x")), "new folders are gone too")
	eventually(t, historyLen(p.getModel(), 0, 1), "can be redone")
	press("ctrl+r")
	eventually(t, hasContent(created, ""), "file is back")
	eventually(t, historyLen(p.getModel(), 1, 0), "can be undone again")

	// Somebody writes to the file, so undo must keep its hands off
	require.NoError(t, os.WriteFile(created, []byte("work"), 0o644))
	press("u")
	eventually(t, func() bool { return p.getModel().notifyModel.IsOpen() }, "says why")
	assert.True(t, hasContent(created, "work")())
}

func TestUndoPaste(t *testing.T) {
	for _, cut := range []bool{false, true} {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
		utils.SetupDirectories(t, src, dst)
		file := filepath.Join(src, "a.txt")
		require.NoError(t, os.WriteFile(file, []byte("new"), 0o644))
		// Same name at the destination: must survive
		require.NoError(t, os.WriteFile(filepath.Join(dst, "a.txt"), []byte("old"), 0o644))
		pasted := filepath.Join(dst, "a(1).txt")

		m := defaultTestModel(dst)
		m.clipboard.Reset(cut)
		m.clipboard.Add(file)
		var history = &m.history
		msg := m.executePasteOperation(&m.processBarModel, dst, m.clipboard.GetItems(), cut, 0)
		require.IsType(t, PasteOperationMsg{}, msg)
		require.True(t, hasContent(pasted, "new")())
		assert.True(t, hasContent(filepath.Join(dst, "a.txt"), "old")())
		assert.Equal(t, cut, isGone(file)())

		entry, ok := history.take(false)
		require.True(t, ok)
		reverse, rest, err := entry.run()
		require.NoError(t, err)
		assert.Empty(t, rest.steps)
		assert.True(t, isGone(pasted)())
		assert.True(t, hasContent(file, "new")())

		// Redo. For a copy this also takes the file out of the Trash.
		_, _, err = reverse.run()
		require.NoError(t, err)
		assert.True(t, hasContent(pasted, "new")())
	}
}

func TestUndoRename(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	require.NoError(t, os.WriteFile(a, []byte("A"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("B"), 0o644))
	m := defaultTestModel(dir)
	if !m.hasTrash {
		t.Skip("no trash here")
	}

	// Replaces b, which undo has to bring back as well
	m.renameWithUndo(a, b)
	require.True(t, isGone(a)())
	require.True(t, hasContent(b, "A")())
	entry, ok := m.history.take(false)
	require.True(t, ok)
	_, _, err := entry.run()
	require.NoError(t, err)
	assert.True(t, hasContent(a, "A")())
	assert.True(t, hasContent(b, "B")())
}

func TestUndoNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	require.NoError(t, os.WriteFile(b, []byte("B"), 0o644))
	var entry undoEntry
	entry.addMoved(a, b)

	require.NoError(t, os.WriteFile(a, []byte("newer"), 0o644))
	_, rest, err := entry.run()
	require.ErrorContains(t, err, "already another a.txt")
	assert.Len(t, rest.steps, 1, "worth another try")
	assert.True(t, hasContent(a, "newer")())
	assert.True(t, hasContent(b, "B")())

	require.NoError(t, os.Remove(b))
	_, rest, err = entry.run()
	require.ErrorIs(t, err, errStale)
	assert.Empty(t, rest.steps, "must not block older entries")
}

func TestUndoPermanentDelete(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	utils.SetupFiles(t, file)
	m := defaultTestModel(dir)
	m.deleteOperation(&m.processBarModel, []string{file}, false, 0)
	require.True(t, isGone(file)())

	assert.Nil(t, m.getUndoCmd(false))
	assert.True(t, m.notifyModel.IsOpen())
	assert.Equal(t, deletedForGood, m.notifyModel.GetContent())
	assert.True(t, historyLen(m, 0, 0)())
}
