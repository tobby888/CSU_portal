package main

import (
	"bytes"
	"os"
	"strings"
	"sync"
)

// rotatingFile is an append-only log file that keeps one backup (<path>.1)
// once it grows past maxSize. Used by the Windows service, which has no console.
type rotatingFile struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	f       *os.File
	size    int64
}

func openRotating(path string, maxSize int64) (*rotatingFile, error) {
	r := &rotatingFile{path: path, maxSize: maxSize}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *rotatingFile) open() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	r.f, r.size = f, fi.Size()
	return nil
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.size+int64(len(p)) > r.maxSize && r.size > 0 {
		r.rotate()
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

// rotate moves the current file to <path>.1. If that fails (for example a
// reader holds the file open on Windows) it keeps appending and retries later.
func (r *rotatingFile) rotate() {
	r.f.Close()
	os.Remove(r.path + ".1")
	os.Rename(r.path, r.path+".1")
	if err := r.open(); err != nil {
		// Last resort: keep logging somewhere rather than losing lines.
		r.f, r.size = os.Stderr, 0
	}
}

func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Close()
}

// tailLines returns the last n lines of the file at path.
func tailLines(path string, n int) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimRight(data, "\r\n")
	if len(data) == 0 {
		return nil, nil
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}
