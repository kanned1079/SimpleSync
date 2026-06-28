package watcher

import (
	"SimpleSync/pkg/config"
	"SimpleSync/pkg/sync"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
)

// WatcherDaemon manages fsnotify watchers for all sync pairs.
type WatcherDaemon struct {
	cfg    *config.Config
	dbPath string
	stopCh chan struct{}
}

// NewWatcherDaemon creates a new daemon instance.
func NewWatcherDaemon(cfg *config.Config, dbPath string) *WatcherDaemon {
	return &WatcherDaemon{
		cfg:    cfg,
		dbPath: dbPath,
		stopCh: make(chan struct{}),
	}
}

// Start launches the watcher goroutines for all configured sync pairs.
func (d *WatcherDaemon) Start() {
	log.Println("Starting SimpleSync daemon...")

	for _, pair := range d.cfg.SyncPairs {
		go d.watchPair(pair)
	}

	// Wait until stopped
	<-d.stopCh
	log.Println("Daemon stopped.")
}

// Stop stops the daemon.
func (d *WatcherDaemon) Stop() {
	close(d.stopCh)
}

func (d *WatcherDaemon) watchPair(pair config.SyncPair) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Printf("[%s] Error creating watcher: %v\n", pair.Name, err)
		return
	}
	defer watcher.Close()

	// Track if sync is in progress to prevent self-triggered loops
	var isSyncing atomic.Bool

	// Thread-safe map to keep track of currently watched directories
	var mu gosync.Mutex
	watchedDirs := make(map[string]bool)

	// recursiveWatch registers a directory and all subdirectories
	recursiveWatch := func(root string) {
		err := filepath.WalkDir(root, func(path string, de fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil // continue
			}
			if de.IsDir() {
				rel, _ := filepath.Rel(root, path)
				rel = filepath.ToSlash(rel)
				if rel != "." && sync.ShouldExclude(rel, true, pair.Exclude) {
					return filepath.SkipDir
				}
				mu.Lock()
				if !watchedDirs[path] {
					if err := watcher.Add(path); err == nil {
						watchedDirs[path] = true
					}
				}
				mu.Unlock()
			}
			return nil
		})
		if err != nil {
			log.Printf("[%s] Walk error while setting up watcher for %s: %v\n", pair.Name, root, err)
		}
	}

	// Initial watch setup
	recursiveWatch(pair.Src)
	if pair.Mode == "twoway" {
		recursiveWatch(pair.Dst)
	}

	log.Printf("[%s] Watching for changes. Src: %s, Dst: %s\n", pair.Name, pair.Src, pair.Dst)

	// Timer for debouncing file events
	var timer *time.Timer
	debounceDuration := 5 * time.Second

	// Trigger channel to run sync
	runSyncCh := make(chan struct{}, 1)

	// Background worker for running syncs
	go func() {
		for {
			select {
			case <-runSyncCh:
				// Lock syncing
				if isSyncing.CompareAndSwap(false, true) {
					// 1. Temporarily release all watches to unlock folders on Windows during copy/deletes
					mu.Lock()
					for dir := range watchedDirs {
						_ = watcher.Remove(dir)
					}
					watchedDirs = make(map[string]bool) // Clear tracked directories
					mu.Unlock()

					// 2. Run the sync (interactive = false since this is a daemon)
					_, err := sync.RunSync(pair, d.dbPath, false)
					if err != nil {
						log.Printf("[%s] Sync execution error: %v\n", pair.Name, err)
					}

					// 3. Re-scan and re-add watches to folder A and B
					recursiveWatch(pair.Src)
					if pair.Mode == "twoway" {
						recursiveWatch(pair.Dst)
					}

					// Let in-flight system events settle to avoid self-trigger loop
					time.Sleep(2 * time.Second)
					isSyncing.Store(false)
				}
			case <-d.stopCh:
				return
			}
		}
	}()

	// Event listener loop
	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}

			// If we are currently executing a sync, ignore all incoming events to prevent loops
			if isSyncing.Load() {
				continue
			}

			// Determine which root this path belongs to, and calculate its relative path
			var relPath string
			var isSrc bool
			var matched bool

			// Check if the modified file/folder is inside Folder A
			if rel, err := filepath.Rel(pair.Src, event.Name); err == nil && !strings.HasPrefix(rel, "..") {
				relPath = rel
				isSrc = true
				matched = true
			} else if pair.Mode == "twoway" {
				// Check if the modified file/folder is inside Folder B
				if rel, err := filepath.Rel(pair.Dst, event.Name); err == nil && !strings.HasPrefix(rel, "..") {
					relPath = rel
					isSrc = false
					matched = true
				}
			}

			if !matched {
				continue
			}

			relPath = filepath.ToSlash(relPath)

			// Ignore changes to SQLite database files, temp files, or excluded items
			if relPath == "" || relPath == "." || filepath.Base(event.Name) == "simplesync.db" || filepath.Base(event.Name) == "simplesync.db-journal" {
				continue
			}
			if sync.ShouldExclude(relPath, false, pair.Exclude) {
				continue
			}

			// If a watched folder is deleted/renamed by user, remove its watch immediately to unlock it
			if event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
				mu.Lock()
				if watchedDirs[event.Name] {
					_ = watcher.Remove(event.Name)
					delete(watchedDirs, event.Name)
				}
				mu.Unlock()
			}

			// If a new directory is created, we must watch it recursively
			if event.Has(fsnotify.Create) {
				fi, err := os.Stat(event.Name)
				if err == nil && fi.IsDir() {
					log.Printf("[%s] New directory detected: %s. Adding to watcher.\n", pair.Name, event.Name)
					if isSrc {
						recursiveWatch(event.Name)
					} else if pair.Mode == "twoway" {
						recursiveWatch(event.Name)
					}
				}
			}

			// Log the change event and reset/trigger debounce
			log.Printf("[%s] File change detected: %s (%s)\n", pair.Name, relPath, event.Op)

			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(debounceDuration, func() {
				// Send non-blocking signal to run sync
				select {
				case runSyncCh <- struct{}{}:
				default:
				}
			})

		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			log.Printf("[%s] Watcher error: %v\n", pair.Name, err)

		case <-d.stopCh:
			if timer != nil {
				timer.Stop()
			}
			return
		}
	}
}
