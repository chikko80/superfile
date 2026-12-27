package internal

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/yorukot/superfile/src/internal/trash"
	"github.com/yorukot/superfile/src/internal/ui/filepanel"
	"github.com/yorukot/superfile/src/internal/ui/notify"
	"github.com/yorukot/superfile/src/internal/ui/processbar"
	"github.com/yorukot/superfile/src/pkg/utils"
)

// Cancel typing modal e.g. create file or directory
func (m *model) cancelTypingModal() {
	m.typingModal.textInput.Blur()
	m.typingModal.open = false
}

// Confirm to create file or directory. Returns the topmost path that did not exist before,
// or an empty string if nothing was created.
func createItem(location, item string) (string, error) {
	if err := checkFileNameValidity(item); err != nil {
		slog.Error("Errow while createItem during item creation", "error", err)
		return "", err
	}
	path := filepath.Join(location, item)
	created := ""
	if !strings.HasSuffix(item, string(filepath.Separator)) {
		path, _ = renameIfDuplicate(path)
		created = firstMissingPath(path)
		if err := os.MkdirAll(filepath.Dir(path), utils.UserDirPerm); err != nil {
			slog.Error("Error while createItem during directory creation", "error", err)
			return "", err
		}
		f, err := os.Create(path)
		if err != nil {
			slog.Error("Error while createItem during file creation", "error", err)
			return "", err
		}
		defer f.Close()
	} else {
		created = firstMissingPath(path)
		err := os.MkdirAll(path, utils.UserDirPerm)
		if err != nil {
			slog.Error("Error while createItem during directory creation", "error", err)
			return "", err
		}
	}
	return created, nil
}

// firstMissingPath returns the topmost part of path that does not exist,
// or an empty string if all of it does.
func firstMissingPath(path string) string {
	missing := ""
	for {
		if _, err := os.Lstat(path); err == nil || filepath.Dir(path) == path {
			return missing
		}
		missing = path
		path = filepath.Dir(path)
	}
}

func (m *model) getCreateCmd() tea.Cmd {
	if !m.typingModal.open {
		return nil
	}

	items := []string{m.typingModal.textInput.Value()}
	location := m.typingModal.location

	reqID := m.nextIoReqCnt()
	slog.Debug("Submitting create request", "id", reqID, "items cnt", len(items))
	m.cancelTypingModal()
	return func() tea.Msg {
		return m.createOperation(&m.processBarModel, location, items, reqID)
	}
}

func (m *model) createOperation(
	processBarModel *processbar.Model,
	location string,
	items []string,
	reqID int,
) tea.Msg {
	if len(items) == 0 {
		return NewCreateOperationMsg(processbar.Cancelled, reqID)
	}
	p, err := processBarModel.SendAddProcessMsg(filepath.Base(items[0]), processbar.OpCreate, len(items), true)
	if err != nil {
		slog.Error("Cannot spawn a new process", "error", err)
		return NewCreateOperationMsg(processbar.Failed, reqID)
	}
	var undo undoEntry
	finalizer := func(state processbar.ProcessState, reqID int) tea.Msg {
		m.history.record(undo)
		return NewCreateOperationMsg(state, reqID)
	}
	processor := makeCreateProcessor(location, p, processBarModel, &undo)
	msg := m.runFileProcessor(processor, finalizer, items, reqID)
	return msg
}

func makeCreateProcessor(location string,
	process processbar.Process,
	processBarModel *processbar.Model, undo *undoEntry) processbar.FileListProcessor {
	processorFunction := func(items []string) (processbar.Process, []string) {
		notProcessed := make([]string, 0)
		if len(items) == 0 {
			markProcessDone(process, processBarModel)
			return process, notProcessed
		}

		for i, item := range items {
			created, err := createItem(location, item)
			if err != nil {
				process.State = processbar.Failed
				slog.Error("Error in create operation", "item", item, "error", err)
				process.ErrorMsg = formatFileError(item, err)
				notProcessed = items[i:]
				break
			}
			if created != "" {
				undo.addToTrash(created)
			}
			process.CurrentFile = filepath.Base(item)
			process.Done++
			processBarModel.TrySendingUpdateProcessMsg(process)
		}

		if process.State != processbar.Failed {
			process.State = processbar.Successful
			markProcessDone(process, processBarModel)
		}
		return process, notProcessed
	}
	return processorFunction
}

// Cancel rename file or directory
func (m *model) cancelRename() {
	panel := m.getFocusedFilePanel()
	panel.Rename.Blur()
	panel.Renaming = false
	m.fileModel.Renaming = false
}

// Connfirm rename file or directory
func (m *model) confirmRename() {
	panel := m.getFocusedFilePanel()

	// Although we dont expect this to happen based on our current flow
	// Just adding it here to be safe
	if panel.Empty() {
		slog.Error("confirmRename called on empty panel")
		return
	}

	oldPath := panel.GetFocusedItem().Location
	newPath := filepath.Join(panel.Location, panel.Rename.Value())

	if oldPath != newPath {
		m.renameWithUndo(oldPath, newPath)
	}
	m.fileModel.Renaming = false
	panel.Rename.Blur()
	panel.Renaming = false
}

func (m *model) renameWithUndo(oldPath, newPath string) {
	var undo undoEntry
	defer func() { m.history.record(undo) }()

	// The user agreed to replace an existing file. Keep it in the Trash, so undo can restore it.
	oldInfo, oldErr := os.Lstat(oldPath)
	newInfo, newErr := os.Lstat(newPath)
	if oldErr == nil && newErr == nil && !oldInfo.IsDir() && !newInfo.IsDir() &&
		!os.SameFile(oldInfo, newInfo) && m.hasTrash && trash.Available(newPath) {
		result, err := trash.Move(newPath)
		if err != nil {
			slog.Error("Error while moving replaced file to trash", "error", err)
			m.notifyModel = notify.New(true, "Can't rename",
				"The existing file could not be moved to the trash can.", notify.NoAction)
			return
		}
		undo.addTrashed(result)
	}

	// Rename the file
	if err := os.Rename(oldPath, newPath); err != nil {
		slog.Error("Error while confirmRename during rename", "error", err)
		return
	}
	undo.addMoved(oldPath, newPath)
}

func (m *model) confirmSortOptions() {
	panel := m.getFocusedFilePanel()
	panel.SortKind = m.sortModal.GetSelectedKind()
	m.sortModal.Close()
}

// Cancel search, this will clear all searchbar input
func (m *model) cancelSearch() {
	panel := m.getFocusedFilePanel()
	panel.SearchBar.Blur()
	panel.SearchBar.SetValue("")
}

// Confirm search. This will exit the search bar and filter the files
func (m *model) confirmSearch() {
	panel := m.getFocusedFilePanel()
	panel.SearchBar.Blur()
	// Big folders refresh with a delay, but n and N need the matches now
	m.fileModel.UpdateFilePanelsIfNeeded(true)
}

func (m *model) getFocusedFilePanel() *filepanel.Model {
	return m.fileModel.GetFocusedFilePanel()
}
