package sync

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// FileInfo contains the metadata of a local file.
type FileInfo struct {
	RelPath string
	AbsPath string
	Size    int64
	ModTime int64 // Unix timestamp (seconds)
	IsDir   bool
}

// ScanDirectory walks the directory under basePath and returns a map of all files (relative path -> FileInfo).
func ScanDirectory(basePath string, excludes []string) (map[string]FileInfo, error) {
	files := make(map[string]FileInfo)
	basePath = filepath.Clean(basePath)

	err := filepath.WalkDir(basePath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// If path is the basePath itself and it fails, return error.
			if path == basePath {
				return err
			}
			// Otherwise ignore/log error and continue
			return nil
		}

		// Calculate relative path
		relPath, err := filepath.Rel(basePath, path)
		if err != nil {
			return fmt.Errorf("failed to get relative path: %w", err)
		}

		if relPath == "." {
			return nil // skip root directory itself
		}

		// Normalize paths to use forward slashes for cross-platform consistency in DB and comparisons
		relPath = filepath.ToSlash(relPath)

		// Check if we should exclude
		if ShouldExclude(relPath, d.IsDir(), excludes) {
			if d.IsDir() {
				return filepath.SkipDir // Skip scanning inside this directory
			}
			return nil // Skip this file
		}

		if d.IsDir() {
			return nil // We only track file states in the DB, though directories are created on demand.
		}

		info, err := d.Info()
		if err != nil {
			return nil // skip if we can't read info
		}

		files[relPath] = FileInfo{
			RelPath: relPath,
			AbsPath: path,
			Size:    info.Size(),
			ModTime: info.ModTime().Unix(),
			IsDir:   false,
		}

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("failed to walk directory %s: %w", basePath, err)
	}

	return files, nil
}

// ShouldExclude checks if a relative path matches any of the exclude patterns.
func ShouldExclude(relPath string, isDir bool, excludes []string) bool {
	if len(excludes) == 0 {
		return false
	}

	// Split relative path into segments to match pattern against directory names
	segments := strings.Split(relPath, "/")
	filename := segments[len(segments)-1]

	for _, pattern := range excludes {
		// Normalize pattern slashes
		pattern = filepath.ToSlash(pattern)

		// 1. Match against the whole relative path (e.g. "logs/*.log" or "temp/cache")
		if matched, _ := filepath.Match(pattern, relPath); matched {
			return true
		}

		// 2. Match against individual segments (e.g. ".git" or "node_modules")
		for _, seg := range segments {
			if matched, _ := filepath.Match(pattern, seg); matched {
				return true
			}
		}

		// 3. Match against filename only
		if matched, _ := filepath.Match(pattern, filename); matched {
			return true
		}

		// 4. Simple prefix/suffix matches if pattern doesn't contain glob wildcards
		if !strings.ContainsAny(pattern, "*?[") {
			if relPath == pattern || strings.HasPrefix(relPath, pattern+"/") {
				return true
			}
			for _, seg := range segments {
				if seg == pattern {
					return true
				}
			}
		}
	}

	return false
}
