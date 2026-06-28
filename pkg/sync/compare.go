package sync

import (
	"SimpleSync/pkg/config"
	"SimpleSync/pkg/db"
)

// OpType represents the synchronization operation to be performed.
type OpType string

const (
	OpCopyAToB  OpType = "copy_a_to_b"
	OpCopyBToA  OpType = "copy_b_to_a"
	OpDeleteA   OpType = "delete_a"
	OpDeleteB   OpType = "delete_b"
	OpConflict  OpType = "conflict"
	OpUpdateDb  OpType = "update_db" // No file move, just update/insert DB (e.g. files already match)
	OpDeleteDb  OpType = "delete_db" // Clean up DB entry (e.g. files deleted on both sides)
	OpNone      OpType = "none"
)

// SyncAction represents a plan action for a single file.
type SyncAction struct {
	Op             OpType
	RelPath        string
	SrcFile        *FileInfo
	DstFile        *FileInfo
	DbFile         *db.FileState
	ConflictReason string
	Error          error
}

// Compare analyzes the differences between folder A, folder B, and the DB history,
// producing a list of actions to perform.
func Compare(pair config.SyncPair, curA map[string]FileInfo, curB map[string]FileInfo, dbStates map[string]db.FileState) []SyncAction {
	var actions []SyncAction

	// If it's one-way sync, we don't need three-way comparison with DB states.
	if pair.Mode == "oneway-incremental" || pair.Mode == "oneway-mirror" {
		return compareOneWay(pair, curA, curB)
	}

	// Two-way sync: Three-way comparison
	// Collect all unique relative paths across A, B, and DB states.
	allPaths := make(map[string]bool)
	for p := range curA {
		allPaths[p] = true
	}
	for p := range curB {
		allPaths[p] = true
	}
	for p := range dbStates {
		allPaths[p] = true
	}

	for p := range allPaths {
		fileA, existsA := curA[p]
		fileB, existsB := curB[p]
		fileDb, existsDb := dbStates[p]

		var fA *FileInfo
		if existsA {
			fA = &fileA
		}
		var fB *FileInfo
		if existsB {
			fB = &fileB
		}
		var fDb *db.FileState
		if existsDb {
			fDb = &fileDb
		}

		action := SyncAction{
			RelPath: p,
			SrcFile: fA,
			DstFile: fB,
			DbFile:  fDb,
		}

		if existsA && existsB && existsDb {
			// File exists in all three places. Check modifications.
			modifiedA := (fileA.Size != fileDb.Size || fileA.ModTime != fileDb.ModTime)
			modifiedB := (fileB.Size != fileDb.Size || fileB.ModTime != fileDb.ModTime)

			if !modifiedA && !modifiedB {
				// No changes on either side
				action.Op = OpNone
			} else if modifiedA && !modifiedB {
				// Only A changed -> Sync A to B
				action.Op = OpCopyAToB
			} else if !modifiedA && modifiedB {
				// Only B changed -> Sync B to A
				action.Op = OpCopyBToA
			} else {
				// Both modified -> Conflict!
				// However, if they were modified to be identical in size/modtime (or content), we can just update DB.
				if fileA.Size == fileB.Size && fileA.ModTime == fileB.ModTime {
					action.Op = OpUpdateDb
				} else {
					action.Op = OpConflict
					action.ConflictReason = "File modified on both A and B sides independently"
				}
			}

		} else if existsA && existsB && !existsDb {
			// File exists in A and B, but has no record in the DB (newly added in both, or DB lost).
			// If they are identical in size and mod_time, we just need to register them in DB.
			if fileA.Size == fileB.Size && fileA.ModTime == fileB.ModTime {
				action.Op = OpUpdateDb
			} else {
				// Otherwise, they conflict since we don't know which is correct.
				action.Op = OpConflict
				action.ConflictReason = "File created on both A and B sides independently with different metadata"
			}

		} else if existsA && !existsB && existsDb {
			// Exists in A and DB, but deleted in B.
			modifiedA := (fileA.Size != fileDb.Size || fileA.ModTime != fileDb.ModTime)
			if modifiedA {
				// A modified it, but B deleted it. Conflict!
				action.Op = OpConflict
				action.ConflictReason = "File modified on A side but deleted on B side"
			} else {
				// A didn't change it, B deleted it. Sync deletion: delete in A.
				action.Op = OpDeleteA
			}

		} else if !existsA && existsB && existsDb {
			// Exists in B and DB, but deleted in A.
			modifiedB := (fileB.Size != fileDb.Size || fileB.ModTime != fileDb.ModTime)
			if modifiedB {
				// B modified it, but A deleted it. Conflict!
				action.Op = OpConflict
				action.ConflictReason = "File modified on B side but deleted on A side"
			} else {
				// B didn't change it, A deleted it. Sync deletion: delete in B.
				action.Op = OpDeleteB
			}

		} else if existsA && !existsB && !existsDb {
			// Newly created in A. Sync to B.
			action.Op = OpCopyAToB

		} else if !existsA && existsB && !existsDb {
			// Newly created in B. Sync to A.
			action.Op = OpCopyBToA

		} else if !existsA && !existsB && existsDb {
			// Existed in DB, but deleted in both A and B. Remove from DB.
			action.Op = OpDeleteDb
		}

		if action.Op != OpNone {
			actions = append(actions, action)
		}
	}

	return actions
}

// compareOneWay compares directories for one-way sync (A to B).
func compareOneWay(pair config.SyncPair, curA map[string]FileInfo, curB map[string]FileInfo) []SyncAction {
	var actions []SyncAction

	// 1. Check A's files
	for p, fileA := range curA {
		fileB, existsB := curB[p]

		var fB *FileInfo
		if existsB {
			fB = &fileB
		}

		fa := fileA
		action := SyncAction{
			RelPath: p,
			SrcFile: &fa,
			DstFile: fB,
		}

		if !existsB {
			// File exists in A but not in B -> Copy to B
			action.Op = OpCopyAToB
		} else {
			// File exists in both. Check if different (size or modification time).
			// If A is different, we sync it to B.
			if fileA.Size != fileB.Size || fileA.ModTime != fileB.ModTime {
				action.Op = OpCopyAToB
			} else {
				action.Op = OpNone
			}
		}

		if action.Op != OpNone {
			actions = append(actions, action)
		}
	}

	// 2. Check B's files (for deletions if mirror mode)
	if pair.Mode == "oneway-mirror" {
		for p, fileB := range curB {
			if _, existsA := curA[p]; !existsA {
				fb := fileB
				actions = append(actions, SyncAction{
					Op:      OpDeleteB,
					RelPath: p,
					DstFile: &fb,
				})
			}
		}
	}

	return actions
}
