package folderkind

import (
	"os"
	"path/filepath"
)

// A browser has no personal folders. The core classifies its own.

func volumeRoot(path string, _ os.FileInfo) (bool, error) { return filepath.Dir(path) == path, nil }

func personalDirectories(string) ([]Place, error) { return nil, nil }
