package logging

import (
	"fmt"
	"os"
	"sync"
)

// RotatingWriter is an io.Writer appending to a file, rotating it once it
// grows past a maximum size. Rotated files are renamed to path.1, path.2, ...
// up to path.N, path.1 being the most recent. It is safe for concurrent use.
type RotatingWriter struct {
	mu         sync.Mutex
	path       string
	maxBytes   int64
	maxBackups int
	f          *os.File
	size       int64
}

// NewRotatingWriter opens (or creates) the file at path for appending.
// maxBytes <= 0 disables rotation. maxBackups is the number of rotated files
// to keep; 0 means the file is discarded on rotation.
func NewRotatingWriter(path string, maxBytes int64, maxBackups int) (*RotatingWriter, error) {
	w := &RotatingWriter{path: path}
	w.setLimits(maxBytes, maxBackups)
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

// Path returns the path of the file being written to.
func (w *RotatingWriter) Path() string {
	return w.path
}

func (w *RotatingWriter) setLimits(maxBytes int64, maxBackups int) {
	if maxBackups < 0 {
		maxBackups = 0
	}
	w.maxBytes = maxBytes
	w.maxBackups = maxBackups
}

// SetLimits changes the rotation limits. They take effect on the next write.
func (w *RotatingWriter) SetLimits(maxBytes int64, maxBackups int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.setLimits(maxBytes, maxBackups)
}

func (w *RotatingWriter) open() error {
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
	if err != nil {
		return fmt.Errorf("failed to open log file: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("failed to stat log file: %w", err)
	}
	w.f = f
	w.size = fi.Size()
	return nil
}

// Write appends p to the file, rotating it first if p would make the file
// exceed the maximum size.
func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.f == nil {
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	if w.maxBytes > 0 && w.size > 0 && int64(len(p)) > w.maxBytes-w.size {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *RotatingWriter) backupName(i int) string {
	return fmt.Sprintf("%s.%d", w.path, i)
}

func (w *RotatingWriter) rotate() error {
	if err := w.f.Close(); err != nil {
		return fmt.Errorf("failed to close log file: %w", err)
	}
	w.f = nil

	if w.maxBackups == 0 {
		if err := os.Remove(w.path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to remove log file: %w", err)
		}
	} else {
		if err := os.Remove(w.backupName(w.maxBackups)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to remove old log file: %w", err)
		}
		for i := w.maxBackups - 1; i >= 1; i-- {
			if err := os.Rename(w.backupName(i), w.backupName(i+1)); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("failed to rotate log file: %w", err)
			}
		}
		if err := os.Rename(w.path, w.backupName(1)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to rotate log file: %w", err)
		}
	}
	return w.open()
}

// Reopen closes and reopens the file at the same path. This is intended to
// be called after an external tool (e.g. logrotate) has moved the file.
func (w *RotatingWriter) Reopen() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil {
		w.f.Close()
		w.f = nil
	}
	return w.open()
}

// Close closes the file. A subsequent Write reopens it.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}
