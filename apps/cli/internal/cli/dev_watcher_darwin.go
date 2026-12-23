//go:build darwin

package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
)

const maxKqueueWatchedFDs = 4096

type devFileStamp struct {
	mtimeNano int64
	size      int64
}

type devFileWatcher struct {
	root     string
	kq       int
	eventsCh chan []string
	doneCh   chan struct{}

	mu      sync.Mutex
	closed  bool
	fdToPath map[int]string
	pathToFD map[string]int
	isDir    map[string]bool
	stamps   map[string]devFileStamp
}

func newDevFileWatcher(root string) (*devFileWatcher, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	kq, err := syscall.Kqueue()
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(kq)

	w := &devFileWatcher{
		root:     absRoot,
		kq:       kq,
		eventsCh: make(chan []string, 64),
		doneCh:   make(chan struct{}),
		fdToPath: make(map[int]string, 256),
		pathToFD: make(map[string]int, 256),
		isDir:    make(map[string]bool, 64),
		stamps:   make(map[string]devFileStamp, 256),
	}

	var initialChanges []syscall.Kevent_t
	_ = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if shouldSkipDevWatchDir(d.Name()) && path != absRoot {
				return filepath.SkipDir
			}
			if ev, ok := w.openWatchLocked(path, true); ok {
				initialChanges = append(initialChanges, ev)
			}
			return nil
		}
		if !isWatchedDevFile(path) {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			w.stamps[path] = devFileStamp{mtimeNano: info.ModTime().UnixNano(), size: info.Size()}
		}
		if ev, ok := w.openWatchLocked(path, false); ok {
			initialChanges = append(initialChanges, ev)
		}
		return nil
	})

	if len(initialChanges) > 0 {
		if _, err := syscall.Kevent(kq, initialChanges, nil, nil); err != nil {
			w.Close()
			return nil, err
		}
	}

	go w.loop()
	return w, nil
}

func (w *devFileWatcher) IsNative() bool { return true }

func (w *devFileWatcher) Events() <-chan []string { return w.eventsCh }

func (w *devFileWatcher) openWatchLocked(path string, dir bool) (syscall.Kevent_t, bool) {
	if _, exists := w.pathToFD[path]; exists {
		return syscall.Kevent_t{}, false
	}
	if len(w.fdToPath) >= maxKqueueWatchedFDs {
		return syscall.Kevent_t{}, false
	}
	fd, err := syscall.Open(path, syscall.O_EVTONLY, 0)
	if err != nil {
		return syscall.Kevent_t{}, false
	}
	syscall.CloseOnExec(fd)
	w.fdToPath[fd] = path
	w.pathToFD[path] = fd
	if dir {
		w.isDir[path] = true
	}
	return syscall.Kevent_t{
		Ident:  uint64(fd),
		Filter: syscall.EVFILT_VNODE,
		Flags:  syscall.EV_ADD | syscall.EV_ENABLE | syscall.EV_CLEAR,
		Fflags: syscall.NOTE_WRITE | syscall.NOTE_EXTEND | syscall.NOTE_ATTRIB | syscall.NOTE_RENAME | syscall.NOTE_DELETE | syscall.NOTE_LINK,
	}, true
}

func (w *devFileWatcher) removeWatchByPathLocked(path string) {
	fd, ok := w.pathToFD[path]
	if !ok {
		return
	}
	delete(w.pathToFD, path)
	delete(w.fdToPath, fd)
	delete(w.isDir, path)
	_ = syscall.Close(fd)
}

func (w *devFileWatcher) loop() {
	defer close(w.doneCh)
	events := make([]syscall.Kevent_t, 64)
	timeout := syscall.Timespec{Sec: 0, Nsec: 250_000_000} // 250ms poll only for clean shutdown check

	for {
		w.mu.Lock()
		closed := w.closed
		kq := w.kq
		w.mu.Unlock()
		if closed {
			return
		}

		n, err := syscall.Kevent(kq, nil, events, &timeout)
		if err != nil {
			if err == syscall.EINTR {
				continue
			}
			return
		}
		if n <= 0 {
			continue
		}

		changedSet := make(map[string]struct{})
		dirsToScan := make(map[string]struct{})
		var newKevents []syscall.Kevent_t

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		for i := 0; i < n; i++ {
			ev := events[i]
			fd := int(ev.Ident)
			path, ok := w.fdToPath[fd]
			if !ok {
				continue
			}
			dir := w.isDir[path]
			deletedOrRenamed := (ev.Fflags & (syscall.NOTE_DELETE | syscall.NOTE_RENAME)) != 0

			if dir {
				if deletedOrRenamed {
					w.removeWatchByPathLocked(path)
					continue
				}
				dirsToScan[path] = struct{}{}
				continue
			}

			if deletedOrRenamed {
				w.removeWatchByPathLocked(path)
				dirsToScan[filepath.Dir(path)] = struct{}{}
			}
			// Check if the file still exists (or was atomically replaced in place).
			if info, sErr := os.Stat(path); sErr == nil && !info.IsDir() {
				stamp := devFileStamp{mtimeNano: info.ModTime().UnixNano(), size: info.Size()}
				if prev, had := w.stamps[path]; !had || prev != stamp {
					w.stamps[path] = stamp
					changedSet[path] = struct{}{}
				}
				if deletedOrRenamed {
					if kev, added := w.openWatchLocked(path, false); added {
						newKevents = append(newKevents, kev)
					}
				}
			} else if deletedOrRenamed {
				delete(w.stamps, path)
			}
		}

		for dirPath := range dirsToScan {
			w.scanDirChangesLocked(dirPath, changedSet, &newKevents)
		}

		if len(newKevents) > 0 && !w.closed {
			_, _ = syscall.Kevent(w.kq, newKevents, nil, nil)
		}
		w.mu.Unlock()

		if len(changedSet) > 0 {
			out := make([]string, 0, len(changedSet))
			for p := range changedSet {
				out = append(out, p)
			}
			sort.Strings(out)
			select {
			case w.eventsCh <- out:
			default:
				// Merge with unread batch if channel is full.
				select {
				case prev := <-w.eventsCh:
					merged := make(map[string]struct{}, len(prev)+len(out))
					for _, f := range prev {
						merged[f] = struct{}{}
					}
					for _, f := range out {
						merged[f] = struct{}{}
					}
					combined := make([]string, 0, len(merged))
					for f := range merged {
						combined = append(combined, f)
					}
					sort.Strings(combined)
					w.eventsCh <- combined
				default:
				}
			}
		}
	}
}

func (w *devFileWatcher) scanDirChangesLocked(dirPath string, changedSet map[string]struct{}, newKevents *[]syscall.Kevent_t) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return
	}
	for _, entry := range entries {
		fullPath := filepath.Join(dirPath, entry.Name())
		if entry.IsDir() {
			if shouldSkipDevWatchDir(entry.Name()) {
				continue
			}
			if _, watched := w.pathToFD[fullPath]; !watched {
				_ = filepath.WalkDir(fullPath, func(p string, d fs.DirEntry, walkErr error) error {
					if walkErr != nil {
						return nil
					}
					if d.IsDir() {
						if shouldSkipDevWatchDir(d.Name()) {
							return filepath.SkipDir
						}
						if kev, added := w.openWatchLocked(p, true); added {
							*newKevents = append(*newKevents, kev)
						}
						return nil
					}
					if !isWatchedDevFile(p) {
						return nil
					}
					if info, iErr := d.Info(); iErr == nil {
						stamp := devFileStamp{mtimeNano: info.ModTime().UnixNano(), size: info.Size()}
						w.stamps[p] = stamp
						changedSet[p] = struct{}{}
					}
					if kev, added := w.openWatchLocked(p, false); added {
						*newKevents = append(*newKevents, kev)
					}
					return nil
				})
			}
			continue
		}
		if !isWatchedDevFile(fullPath) {
			continue
		}
		info, iErr := entry.Info()
		if iErr != nil {
			continue
		}
		stamp := devFileStamp{mtimeNano: info.ModTime().UnixNano(), size: info.Size()}
		if prev, had := w.stamps[fullPath]; !had || prev != stamp {
			w.stamps[fullPath] = stamp
			changedSet[fullPath] = struct{}{}
		}
		if _, watched := w.pathToFD[fullPath]; !watched {
			if kev, added := w.openWatchLocked(fullPath, false); added {
				*newKevents = append(*newKevents, kev)
			}
		}
	}
}

func (w *devFileWatcher) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	for fd := range w.fdToPath {
		_ = syscall.Close(fd)
	}
	w.fdToPath = nil
	w.pathToFD = nil
	w.isDir = nil
	_ = syscall.Close(w.kq)
	w.mu.Unlock()
	<-w.doneCh
}
