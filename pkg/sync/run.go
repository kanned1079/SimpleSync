package sync

import (
	"SimpleSync/pkg/config"
	"SimpleSync/pkg/db"
	"database/sql"
	"fmt"
	"log"
)

// RunSync executes a full sync iteration for a single SyncPair.
// If interactive is false, any conflict under 'interactive' policy is logged and skipped.
func RunSync(pair config.SyncPair, dbPath string, interactive bool) ([]SyncAction, error) {
	log.Printf("[%s] Starting sync: %s <-> %s (Mode: %s)\n", pair.Name, pair.Src, pair.Dst, pair.Mode)

	// 1. Scan directory A
	curA, err := ScanDirectory(pair.Src, pair.Exclude)
	if err != nil {
		return nil, fmt.Errorf("failed to scan source dir '%s': %w", pair.Src, err)
	}

	// 2. Scan directory B
	curB, err := ScanDirectory(pair.Dst, pair.Exclude)
	if err != nil {
		return nil, fmt.Errorf("failed to scan destination dir '%s': %w", pair.Dst, err)
	}

	// 3. Connect to DB and read states (for twoway)
	var dbStates map[string]db.FileState
	var conn *sql.DB

	if pair.Mode == "twoway" {
		conn, err = db.InitDB(dbPath)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize state DB: %w", err)
		}
		defer conn.Close()

		states, err := db.GetFileStates(conn, pair.Name)
		if err != nil {
			return nil, fmt.Errorf("failed to retrieve file states from DB: %w", err)
		}
		dbStates = states
	}

	return runSyncWithConn(pair, curA, curB, dbStates, conn, interactive)
}

func runSyncWithConn(pair config.SyncPair, curA, curB map[string]FileInfo, dbStates map[string]db.FileState, conn *sql.DB, interactive bool) ([]SyncAction, error) {
	var err error

	// 4. Compare
	actions := Compare(pair, curA, curB, dbStates)
	if len(actions) == 0 {
		log.Printf("[%s] No changes detected. Already in sync.\n", pair.Name)
		return nil, nil
	}

	log.Printf("[%s] Found %d actions to perform.\n", pair.Name, len(actions))

	// Start a database transaction if DB connection is active to batch all updates
	var tx *sql.Tx
	var dbTarget db.DBExecer = conn
	if conn != nil {
		tx, err = conn.Begin()
		if err != nil {
			return nil, fmt.Errorf("failed to start database transaction: %w", err)
		}
		dbTarget = tx
		defer tx.Rollback() // Rollback is a no-op if transaction has already been committed
	}

	// 5. Execute actions
	for idx := range actions {
		action := &actions[idx]
		if action.Op == OpConflict {
			if pair.ConflictPolicy == "interactive" {
				if !interactive {
					log.Printf("[%s] WARNING: Skipping conflict file '%s' in non-interactive mode. Resolve manually or change conflict_policy.\n", pair.Name, action.RelPath)
					action.Error = fmt.Errorf("interactive conflict resolution required (skipped)")
					continue
				}
				return nil, fmt.Errorf("interactive conflict resolution required for %s", action.RelPath)
			}
		}

		log.Printf("[%s] Executing %s on %s\n", pair.Name, action.Op, action.RelPath)
		err := ExecuteAction(dbTarget, pair, *action)
		if err != nil {
			log.Printf("[%s] ERROR: Failed to execute action %s for %s: %v\n", pair.Name, action.Op, action.RelPath, err)
			action.Error = err
		}
	}

	// Commit transaction if active
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("failed to commit database transaction: %w", err)
		}
	}

	log.Printf("[%s] Sync completed.\n", pair.Name)
	return actions, nil
}
