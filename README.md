# SimpleSync

A lightweight, high-performance, secure, and user-friendly file synchronization utility written in Go. It supports **One-Way Incremental Sync**, **One-Way Mirror Sync**, and **Two-Way Three-Way Comparison Sync**. It features a real-time background file monitoring daemon (based on `fsnotify`), a cross-platform system tray icon (Systray), and an interactive Terminal UI (TUI) manager built with `bubbletea`.

---

## Key Features

- **Multiple Sync Modes**:
  - `twoway`: Two-way synchronization. Uses a local SQLite database to record history states, performing a three-way diff comparison to accurately identify creations, modifications, and deletions on both sides while preventing conflicts.
  - `oneway-incremental`: One-way incremental sync (A → B; files modified or added in A are copied to B. Files deleted in A are NOT deleted in B, and extra files in B are preserved).
  - `oneway-mirror`: One-way mirror sync (A → B; B is forced to be identical to A. Extra files in B are deleted).
- **Zero-Configuration Onboarding**: If `config.yaml` is missing on startup, the application automatically generates a default template config file along with `./folder_a` and `./folder_b` folders for immediate testing.
- **Optimized SQLite Backend**:
  - Configures SQLite in WAL (Write-Ahead Logging) journal mode and NORMAL synchronous write level to prevent database corruption while speeding up reads and writes.
  - **Batch Transactions**: All file state updates during a sync run are batched and committed inside a single database transaction, boosting database write performance up to 1000x.
- **Fast and Atomic File Copying**:
  - **Dynamic Stability Check**: The 250ms stability check (to verify if a file is still being written to, e.g., active SMB uploads) is dynamically run *only* for files modified within the last 1 minute. Older static files bypass this check and copy instantly.
  - **128KB Transfer Cache**: Employs `io.CopyBuffer` with a 128KB buffer to optimize system calls and accelerate large file transfers.
  - **Temp File + Atomic Rename**: Copies files to a temporary `.tmp` file first. Once copy succeeds and metadata (ModTime) is restored, it atomically renames (`os.Rename`) the file to its final destination, ensuring B is never left with a half-written corrupted file if the sync is cut off.
- **Windows Directory Lock Release**: Prevents Windows directory handle locking issues by dynamically removing `fsnotify` watches during synchronization runs, and immediately releasing watched handles when subdirectories are deleted/renamed by the user in File Explorer.
- **System Tray Daemon (Systray)**:
  - When running `daemon` mode on Windows/macOS, a beautiful circular-arrow tray icon (embedded directly inside the single binary via `go:embed`) appears in the taskbar.
  - Right-click menu allows you to **open the TUI console in a new terminal window** (cross-platform native window spawn), open the configuration file, view logs, or exit.
  - Supports `--no-tray` flag for running as a headless daemon (e.g. systemd or Windows NSSM service).
- **Interactive Terminal UI (TUI)**: An elegant Bubble Tea console interface supporting navigation, adding (`a`), editing (`e`), and deleting (`d`) sync pairs, and resolving conflicts interactively with keyboard shortcuts.

---

## Directory Structure

- [cmd/simplesync/main.go](cmd/simplesync/main.go): Command-line entry point (Cobra subcommands: `sync`, `daemon`, `oneshot`).
- [pkg/config/config.go](pkg/config/config.go): Parsing, validation, and auto-generation of `config.yaml`.
- [pkg/db/state.go](pkg/db/state.go): SQLite database initialization, PRAGMA tuning, and file state schema operations.
- [pkg/sync/scanner.go](pkg/sync/scanner.go): Directory scanner supporting suffix/glob exclusions.
- [pkg/sync/compare.go](pkg/sync/compare.go): Diff comparison engine (One-way and Two-way three-way diff).
- [pkg/sync/execute.go](pkg/sync/execute.go): File copying, directory creation, stability checking, and atomic renaming.
- [pkg/sync/run.go](pkg/sync/run.go): Non-interactive sync runner wrapping file actions in database transactions.
- [pkg/watcher/watcher.go](pkg/watcher/watcher.go): Folder watcher, 5s debouncer, recursive watch setups, and directory unlocking.
- [pkg/tray/tray.go](pkg/tray/tray.go): Cross-platform system tray menu and native terminal window spawner.
- [pkg/tui/tui.go](pkg/tui/tui.go): Bubble Tea terminal user interface and interactive conflict resolution model.

---

## Quick Start

### 1. Compile the Project

Ensure Go (1.25 or higher) is installed.

#### Local Compile (macOS / Linux):
```bash
go build -o simplesync cmd/simplesync/main.go
```

#### Cross-Compile for Windows 64-bit (No CGO dependencies):
```bash
env CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o simplesync.exe cmd/simplesync/main.go
```

### 2. Configure `config.yaml`

If `config.yaml` is missing, running the application once will automatically generate a default template:

```yaml
sync_pairs:
  - name: "default-sync-pair"
    src: "./folder_a"
    dst: "./folder_b"
    mode: "twoway"                 # Options: twoway, oneway-incremental, oneway-mirror
    conflict_policy: "interactive" # Options: interactive, newest-wins, backup, src-wins, dst-wins
    exclude:
      - ".git"
      - "*.tmp"
      - ".DS_Store"
```

---

## Command Usages

### 💡 1. Interactive Sync Manager (TUI)
Great for daily manual syncing, managing directories, and resolving conflicts:
```bash
# Launch the main TUI menu (Press A to add, E to edit, D to delete)
./simplesync sync

# Bypass the main menu and directly sync a specific pair
./simplesync sync --pair default-sync-pair
```

### 💡 2. Real-time Background Monitoring (Daemon)
Monitors files in the background and syncs automatically.

#### Tray Icon Mode (Default):
Run the command directly to start monitoring with a tray icon in the system taskbar:
```bash
./simplesync daemon
```
*Clicking "Open TUI Manager" in the tray menu will automatically spawn a new terminal window running the interactive TUI.*

#### Headless Service Mode:
To run it as a silent background system service without a GUI tray, use:
```bash
./simplesync daemon --no-tray
```

### 💡 3. Single Non-Interactive Sync (Oneshot)
Excellent for scheduling utilities like Crontab:
```bash
# Run sync once for all pairs, print a clean summary report, and exit
./simplesync oneshot

# Run sync once for a specific pair
./simplesync oneshot --pair default-sync-pair
```

---

## Conflict Policies Explained

In `twoway` mode, a conflict is identified when a file has been modified on both Folder A and Folder B since the last sync (or different files with the same name are created on both sides). The engine handles it based on your policy setting:

| Conflict Policy | Behavior | Best Use Case |
| :--- | :--- | :--- |
| **`interactive`** (Default) | In TUI mode, pops up a dialog asking the user to resolve it. In `daemon` mode, **automatically skips the file** and logs a warning to prevent data overwrites. | Critical data where human verification is required. |
| **`newest-wins`** | Compares modification timestamps. The **newest modified file** wins and overwrites the older one. | Standard automated two-way synchronization. |
| **`backup`** | Both versions are preserved! Copies A to B, but renames B's conflicting file to `filename.conflict-TIMESTAMP.ext` before overwriting. | Safe-first synchronization where no modifications should be lost. |
| **`src-wins`** | **Folder A (Src)** always wins, overwriting B's version. | A master-slave directory synchronization architecture. |
| **`dst-wins`** | **Folder B (Dst)** always wins, overwriting A's version. | B master-slave directory synchronization architecture. |

---

## System Service Registration

### 1. Linux (systemd)
Create a service file `/etc/systemd/system/simplesync.service`:
```ini
[Unit]
Description=SimpleSync File Synchronization Daemon
After=network.target

[Service]
Type=simple
User=yourusername
WorkingDirectory=/path/to/SimpleSync
ExecStart=/path/to/SimpleSync/simplesync daemon --no-tray --config /path/to/SimpleSync/config.yaml --db /path/to/SimpleSync/simplesync.db
Restart=on-failure
RestartSec=10

[Install]
WantedBy=multi-user.target
```
Start and enable the service:
```bash
sudo systemctl daemon-reload
sudo systemctl enable simplesync
sudo systemctl start simplesync
```

### 2. Windows Service Setup
We recommend using the open-source utility [NSSM (Non-Sucking Service Manager)](https://nssm.cc/):
1. In an Administrator command prompt, run:
   ```cmd
   nssm install SimpleSync
   ```
2. In the GUI dialog:
   * **Path**: Select your `simplesync.exe`.
   * **Startup directory**: Select the folder containing `simplesync.exe`.
   * **Arguments**: Enter `daemon --no-tray` (or `daemon` to utilize standard redirection).
3. Click **Install service**. SimpleSync will now run silently in the background at startup!
