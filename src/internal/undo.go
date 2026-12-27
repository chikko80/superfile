package internal

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/yorukot/superfile/src/internal/trash"
	"github.com/yorukot/superfile/src/internal/ui/notify"
	"github.com/yorukot/superfile/src/internal/ui/processbar"
	"github.com/yorukot/superfile/src/pkg/utils"
)

const deletedForGood = "The last thing you did was delete files for good.\nThat can't be undone."
const deletedToUnknownPlace = "The files are in the trash can of your system.\nOnly the system can restore them."

// errStale marks an undo step that can never work again
var errStale = errors.New("no longer possible")

// relocation is one step of an undo or a redo. It moves a file and never deletes one:
// what an undo has to remove goes to the Trash.
type relocation struct {
	from      string
	to        string // empty for the Trash
	fromTrash bool
	stamp     string // state of the file when the step was recorded, only for steps to the Trash
}

// undoEntry holds the steps that reverse one file operation. The last one runs first.
type undoEntry struct {
	steps []relocation
	final string // why this operation cannot be undone
}

// undoHistory lives as long as the program.
// File operations record from their own goroutines, hence the mutex.
type undoHistory struct {
	mu      sync.Mutex
	undo    []undoEntry
	redo    []undoEntry
	busy    bool // an undo or redo is running
	pending int  // file operations that are not recorded yet
}

func (h *undoHistory) record(entry undoEntry) {
	if len(entry.steps) == 0 && entry.final == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.undo = append(h.undo, entry)
	h.redo = nil
}

// begin announces a file operation. Call the returned function once it is recorded.
func (h *undoHistory) begin() func() {
	add := func(n int) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.pending += n
	}
	add(1)
	return func() { add(-1) }
}

func (h *undoHistory) isBusy() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.busy
}

func (h *undoHistory) hasPending() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pending > 0
}

// take removes the newest entry. Call finish after running it.
func (h *undoHistory) take(redo bool) (undoEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	stack := &h.undo
	if redo {
		stack = &h.redo
	}
	if len(*stack) == 0 {
		return undoEntry{}, false
	}
	entry := (*stack)[len(*stack)-1]
	*stack = (*stack)[:len(*stack)-1]
	h.busy = true
	return entry, true
}

// finish stores what reverses the steps that ran, and the steps that are still to do.
func (h *undoHistory) finish(redo bool, reverse undoEntry, rest undoEntry) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.busy = false
	from, to := &h.undo, &h.redo
	if redo {
		from, to = to, from
	}
	if len(rest.steps) > 0 {
		*from = append(*from, rest)
	}
	if len(reverse.steps) > 0 {
		*to = append(*to, reverse)
	}
}

// addToTrash records that path came into being, so undo has to move it to the Trash.
func (e *undoEntry) addToTrash(path string) {
	stamp, err := fileStamp(path)
	if err != nil {
		slog.Error("Cannot read new file for undo", "path", path, "error", err)
	}
	e.steps = append(e.steps, relocation{from: path, stamp: stamp})
}

// addTrashed records a file that went to the Trash.
func (e *undoEntry) addTrashed(result trash.Result) {
	if result.TrashedPath == "" {
		e.final = deletedToUnknownPlace
		return
	}
	e.steps = append(e.steps, relocation{from: result.TrashedPath, to: result.OriginalPath, fromTrash: true})
}

func (e *undoEntry) addMoved(from, to string) {
	e.steps = append(e.steps, relocation{from: to, to: from})
}

// run stops at the first step that fails. It returns what reverses the finished steps,
// and the steps that are worth another try.
func (e *undoEntry) run() (undoEntry, undoEntry, error) {
	var reverse undoEntry
	for i := len(e.steps) - 1; i >= 0; i-- {
		back, err := e.steps[i].run()
		if errors.Is(err, errStale) {
			return reverse, undoEntry{steps: e.steps[:i]}, err
		}
		if err != nil {
			return reverse, undoEntry{steps: e.steps[:i+1]}, err
		}
		reverse.steps = append(reverse.steps, back)
	}
	return reverse, undoEntry{}, nil
}

// run moves the file and returns the step that moves it back.
func (r relocation) run() (relocation, error) {
	info, err := os.Lstat(r.from)
	if errors.Is(err, fs.ErrNotExist) {
		return relocation{}, fmt.Errorf("%w: %s is no longer there", errStale, filepath.Base(r.from))
	}
	if err != nil {
		return relocation{}, err
	}

	if r.to == "" {
		return r.runToTrash()
	}

	if _, err = os.Stat(filepath.Dir(r.to)); err != nil {
		return relocation{}, fmt.Errorf("the folder of %s is gone: %w", filepath.Base(r.to), err)
	}
	// It can be the same file if only upper and lower case differ
	existing, err := os.Lstat(r.to)
	if err == nil && !os.SameFile(info, existing) {
		return relocation{}, fmt.Errorf("there is already another %s.\nMove it away and try again", filepath.Base(r.to))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return relocation{}, err
	}
	if err = moveElement(r.from, r.to); err != nil {
		return relocation{}, err
	}
	if !r.fromTrash {
		return relocation{from: r.to, to: r.from}, nil
	}

	if runtime.GOOS == utils.OsLinux {
		// The Trash keeps a note about each file next to it
		trashRoot := filepath.Dir(filepath.Dir(r.from))
		_ = os.Remove(filepath.Join(trashRoot, "info", filepath.Base(r.from)+".trashinfo"))
	}
	var back undoEntry
	back.addToTrash(r.to)
	return back.steps[0], nil
}

func (r relocation) runToTrash() (relocation, error) {
	stamp, err := fileStamp(r.from)
	if err != nil {
		return relocation{}, err
	}
	if stamp != r.stamp {
		return relocation{}, fmt.Errorf("%w: %s has changed since, so it stays", errStale, filepath.Base(r.from))
	}
	result, err := trash.Move(r.from)
	if err != nil {
		return relocation{}, err
	}
	return relocation{from: result.TrashedPath, to: r.from, fromTrash: true}, nil
}

// fileStamp changes when a file, or any file inside a folder, changes.
func fileStamp(root string) (string, error) {
	hash := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Finder writes these on its own
		if entry.Name() == ".DS_Store" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			_, err = fmt.Fprintf(hash, "%q/\n", rel)
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(hash, "%q %v %d %d\n", rel, info.Mode(), info.Size(), info.ModTime().UnixNano())
		return err
	})
	return hex.EncodeToString(hash.Sum(nil)), err
}

// getUndoCmd reverses the last file operation, or the last undo.
func (m *model) getUndoCmd(redo bool) tea.Cmd {
	name, operation := "undo", processbar.OpUndo
	if redo {
		name, operation = "redo", processbar.OpRedo
	}
	notice := func(content string) {
		m.notifyModel = notify.New(true, "Can't "+name, content, notify.NoAction)
	}

	if m.history.isBusy() {
		return nil
	}
	if m.history.hasPending() {
		notice("Files are still being processed.")
		return nil
	}
	entry, ok := m.history.take(redo)
	if !ok {
		notice("There is nothing to " + name + ".")
		return nil
	}
	if len(entry.steps) == 0 {
		m.history.finish(redo, undoEntry{}, undoEntry{})
		notice(entry.final)
		return nil
	}

	reqID := m.nextIoReqCnt()
	return func() tea.Msg {
		last := entry.steps[len(entry.steps)-1]
		displayName := filepath.Base(last.to)
		if last.to == "" {
			displayName = filepath.Base(last.from)
		}
		process, err := m.processBarModel.SendAddProcessMsg(displayName, operation, len(entry.steps), true)
		if err != nil {
			slog.Error("Cannot spawn a new process", "error", err)
		}

		reverse, rest, runErr := entry.run()

		process.Done = len(reverse.steps)
		process.State = processbar.Successful
		if runErr != nil {
			slog.Error("Undo or redo stopped", "operation", name, "error", runErr)
			process.State = processbar.Failed
			process.ErrorMsg = runErr.Error()
		}
		markProcessDone(process, &m.processBarModel)
		m.history.finish(redo, reverse, rest)
		return UndoOperationMsg{BaseMessage: BaseMessage{reqID: reqID}, name: name, err: runErr}
	}
}

type UndoOperationMsg struct {
	BaseMessage

	name string
	err  error
}

func (msg UndoOperationMsg) ApplyToModel(m *model) tea.Cmd {
	m.fileModel.UpdateFilePanelsIfNeeded(true)
	if msg.err != nil {
		m.notifyModel = notify.New(true, "Can't "+msg.name, msg.err.Error(), notify.NoAction)
	}
	return nil
}
