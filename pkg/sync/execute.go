package sync

import (
	"SimpleSync/pkg/config"
	"SimpleSync/pkg/db"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// isFileStable checks if the file size and modification time remain unchanged over a short interval,
// indicating that the file is not currently being written to (e.g. active SMB upload).
func isFileStable(path string) (bool, error) {
	fi1, err := os.Stat(path)
	if err != nil {
		return false, err
	}

	// Wait 250ms to see if size or modTime changes
	time.Sleep(250 * time.Millisecond)

	fi2, err := os.Stat(path)
	if err != nil {
		return false, err
	}

	return fi1.Size() == fi2.Size() && fi1.ModTime().Equal(fi2.ModTime()), nil
}

// CopyFile copies a file from src to dst, preserving the modification time.
// It checks file stability first, and uses a temporary file + rename to achieve atomic writes.
func CopyFile(src, dst string, modTime int64) (int64, error) {
	// 1. Only run the 250ms stability check if the file was modified very recently (within the last 1 minute).
	// Static or older files are already stable and can be copied instantly.
	t := time.Unix(modTime, 0)
	if time.Since(t) < 1*time.Minute {
		stable, err := isFileStable(src)
		if err != nil {
			return 0, fmt.Errorf("failed to check stability of source %s: %w", src, err)
		}
		if !stable {
			return 0, fmt.Errorf("source file %s is currently being modified, skipping sync", src)
		}
	}

	// Ensure the destination directory exists
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return 0, fmt.Errorf("failed to create directory for %s: %w", dst, err)
	}

	sourceFile, err := os.Open(src)
	if err != nil {
		return 0, fmt.Errorf("failed to open source %s: %w", src, err)
	}
	defer sourceFile.Close()

	// 2. Write to a temporary file first (.tmp) to prevent corruption if interrupted
	tmpDst := dst + ".simplesync.tmp"
	destFile, err := os.Create(tmpDst)
	if err != nil {
		return 0, fmt.Errorf("failed to create temp destination %s: %w", tmpDst, err)
	}
	defer func() {
		destFile.Close()
		// Clean up temp file if rename was not successful
		if _, err := os.Stat(tmpDst); err == nil {
			_ = os.Remove(tmpDst)
		}
	}()

	// Allocate a larger 128KB buffer to speed up I/O transfer rates for larger files
	buf := make([]byte, 128*1024)
	bytesCopied, err := io.CopyBuffer(destFile, sourceFile, buf)
	if err != nil {
		return bytesCopied, fmt.Errorf("failed to copy content: %w", err)
	}

	// Close destFile explicitly to flush before modifying metadata
	destFile.Close()

	// Restore modification time on the temp file
	if err := os.Chtimes(tmpDst, t, t); err != nil {
		return bytesCopied, fmt.Errorf("failed to restore modification time on temp file: %w", err)
	}

	// 3. Atomically rename the temp file to the final destination
	if err := os.Rename(tmpDst, dst); err != nil {
		return bytesCopied, fmt.Errorf("failed to rename temp file to destination: %w", err)
	}

	return bytesCopied, nil
}

// BackupConflict renames the target file by appending a timestamp to prevent data loss.
// e.g. path/file.txt -> path/file.txt.conflict.20260628211015
func BackupConflict(path string) (string, error) {
	timestamp := time.Now().Format("20060102150405")
	backupPath := fmt.Sprintf("%s.conflict.%s", path, timestamp)
	if err := os.Rename(path, backupPath); err != nil {
		return "", fmt.Errorf("failed to backup conflict file %s: %w", path, err)
	}
	return backupPath, nil
}

// ExecuteAction executes a single sync action (Copy, Delete, Backup) and updates the SQLite DB state.
func ExecuteAction(dbConn db.DBExecer, pair config.SyncPair, action SyncAction) error {
	srcRoot := pair.Src
	dstRoot := pair.Dst

	srcFullPath := filepath.Join(srcRoot, action.RelPath)
	dstFullPath := filepath.Join(dstRoot, action.RelPath)

	switch action.Op {
	case OpCopyAToB:
		// Copy A -> B
		_, err := CopyFile(srcFullPath, dstFullPath, action.SrcFile.ModTime)
		if err != nil {
			return fmt.Errorf("copy A to B failed: %w", err)
		}
		// Update DB if twoway mode
		if pair.Mode == "twoway" && dbConn != nil {
			err = db.PutFileState(dbConn, pair.Name, action.RelPath, action.SrcFile.Size, action.SrcFile.ModTime, "")
			if err != nil {
				return fmt.Errorf("failed to update state in DB: %w", err)
			}
		}

	case OpCopyBToA:
		// Copy B -> A
		_, err := CopyFile(dstFullPath, srcFullPath, action.DstFile.ModTime)
		if err != nil {
			return fmt.Errorf("copy B to A failed: %w", err)
		}
		// Update DB if twoway mode
		if pair.Mode == "twoway" && dbConn != nil {
			err = db.PutFileState(dbConn, pair.Name, action.RelPath, action.DstFile.Size, action.DstFile.ModTime, "")
			if err != nil {
				return fmt.Errorf("failed to update state in DB: %w", err)
			}
		}

	case OpDeleteA:
		// Delete A
		if err := os.Remove(srcFullPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to delete file in A: %w", err)
		}
		// Update DB if twoway mode
		if pair.Mode == "twoway" && dbConn != nil {
			err := db.DeleteFileState(dbConn, pair.Name, action.RelPath)
			if err != nil {
				return fmt.Errorf("failed to delete state in DB: %w", err)
			}
		}

	case OpDeleteB:
		// Delete B
		if err := os.Remove(dstFullPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to delete file in B: %w", err)
		}
		// Update DB if twoway mode
		if pair.Mode == "twoway" && dbConn != nil {
			err := db.DeleteFileState(dbConn, pair.Name, action.RelPath)
			if err != nil {
				return fmt.Errorf("failed to delete state in DB: %w", err)
			}
		}

	case OpDeleteDb:
		// Just remove DB state record
		if dbConn != nil {
			err := db.DeleteFileState(dbConn, pair.Name, action.RelPath)
			if err != nil {
				return fmt.Errorf("failed to delete state in DB: %w", err)
			}
		}

	case OpUpdateDb:
		// Just register state in DB
		if dbConn != nil {
			var size int64
			var modTime int64
			if action.SrcFile != nil {
				size = action.SrcFile.Size
				modTime = action.SrcFile.ModTime
			} else if action.DstFile != nil {
				size = action.DstFile.Size
				modTime = action.DstFile.ModTime
			} else if action.DbFile != nil {
				size = action.DbFile.Size
				modTime = action.DbFile.ModTime
			}
			err := db.PutFileState(dbConn, pair.Name, action.RelPath, size, modTime, "")
			if err != nil {
				return fmt.Errorf("failed to put state in DB: %w", err)
			}
		}

	case OpConflict:
		// Handle conflict based on policy
		switch pair.ConflictPolicy {
		case "newest-wins":
			if action.SrcFile.ModTime >= action.DstFile.ModTime {
				// A wins
				action.Op = OpCopyAToB
				return ExecuteAction(dbConn, pair, action)
			} else {
				// B wins
				action.Op = OpCopyBToA
				return ExecuteAction(dbConn, pair, action)
			}
		case "src-wins":
			action.Op = OpCopyAToB
			return ExecuteAction(dbConn, pair, action)
		case "dst-wins":
			action.Op = OpCopyBToA
			return ExecuteAction(dbConn, pair, action)
		case "backup":
			// Backup both and sync A to B? Or backup B, copy A to B, backup A, copy B to A?
			// The safest standard behavior: backup B, copy A to B. And backup A, copy B to A.
			// Let's backup the destination and copy source to destination.
			_, err := BackupConflict(dstFullPath)
			if err != nil {
				return fmt.Errorf("failed to backup conflict dst file: %w", err)
			}
			action.Op = OpCopyAToB
			return ExecuteAction(dbConn, pair, action)
		case "interactive":
			// Interactive conflict handling will be done at TUI layer before calling ExecuteAction,
			// or by rewriting the action to CopyAToB or CopyBToA.
			return fmt.Errorf("unresolved interactive conflict for: %s", action.RelPath)
		default:
			return fmt.Errorf("unknown conflict policy: %s", pair.ConflictPolicy)
		}
	}

	return nil
}
