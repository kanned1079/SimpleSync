package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// FileState represents the saved metadata of a file from the last sync.
type FileState struct {
	Path    string
	Size    int64
	ModTime int64
	Hash    string
}

// InitDB initializes the SQLite database at the given path.
// It creates the table if it does not exist and returns the DB connection.
func InitDB(dbPath string) (*sql.DB, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to get absolute path of db: %w", err)
	}

	// Notify the user where the database is located
	fmt.Printf("Using state database at: %s\n", absPath)

	// Ensure the parent directory exists
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create database directory: %w", err)
	}

	db, err := sql.Open("sqlite", absPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite db: %w", err)
	}

	// Apply performance tuning PRAGMAs
	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA cache_size = -2000;", // ~2MB cache
	}
	for _, pragma := range pragmas {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("failed to apply pragma '%s': %w", pragma, err)
		}
	}

	// Create table if not exists
	query := `
	CREATE TABLE IF NOT EXISTS file_states (
		sync_pair TEXT,
		path TEXT,
		size INTEGER,
		mod_time INTEGER,
		hash TEXT,
		PRIMARY KEY (sync_pair, path)
	);`
	if _, err := db.Exec(query); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to create file_states table: %w", err)
	}

	return db, nil
}

// GetFileStates retrieves all file states for a specific sync pair.
func GetFileStates(db *sql.DB, syncPair string) (map[string]FileState, error) {
	query := `SELECT path, size, mod_time, hash FROM file_states WHERE sync_pair = ?`
	rows, err := db.Query(query, syncPair)
	if err != nil {
		return nil, fmt.Errorf("failed to query file states: %w", err)
	}
	defer rows.Close()

	states := make(map[string]FileState)
	for rows.Next() {
		var state FileState
		if err := rows.Scan(&state.Path, &state.Size, &state.ModTime, &state.Hash); err != nil {
			return nil, fmt.Errorf("failed to scan file state: %w", err)
		}
		states[state.Path] = state
	}

	return states, nil
}

// DBExecer abstracts *sql.DB and *sql.Tx to support both direct and transaction-wrapped executions.
type DBExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// PutFileState inserts or updates the state of a single file.
func PutFileState(db DBExecer, syncPair string, path string, size int64, modTime int64, hash string) error {
	query := `
	INSERT INTO file_states (sync_pair, path, size, mod_time, hash)
	VALUES (?, ?, ?, ?, ?)
	ON CONFLICT(sync_pair, path) DO UPDATE SET
		size = excluded.size,
		mod_time = excluded.mod_time,
		hash = excluded.hash
	`
	_, err := db.Exec(query, syncPair, path, size, modTime, hash)
	if err != nil {
		return fmt.Errorf("failed to put file state: %w", err)
	}
	return nil
}

// DeleteFileState removes a file state from the database.
func DeleteFileState(db DBExecer, syncPair string, path string) error {
	query := `DELETE FROM file_states WHERE sync_pair = ? AND path = ?`
	_, err := db.Exec(query, syncPair, path)
	if err != nil {
		return fmt.Errorf("failed to delete file state: %w", err)
	}
	return nil
}
