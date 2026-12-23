//go:build !darwin

package cli

import "errors"

type devFileWatcher struct {
	eventsCh chan []string
}

func newDevFileWatcher(_ string) (*devFileWatcher, error) {
	return nil, errors.New("native kqueue watcher is only available on darwin")
}

func (w *devFileWatcher) IsNative() bool          { return false }
func (w *devFileWatcher) Events() <-chan []string { return w.eventsCh }
func (w *devFileWatcher) Close()                  {}
