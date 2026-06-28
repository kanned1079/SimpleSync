package tui

import (
	"SimpleSync/pkg/config"
	"SimpleSync/pkg/db"
	"SimpleSync/pkg/sync"
	"database/sql"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// State represents the current step in the TUI lifecycle.
type State int

const (
	StateMainMenu State = iota
	StateForm
	StateConfirmDelete
	StateScanning
	StateReviewPlan
	StateResolveConflicts
	StateSyncing
	StateFinished
	StateError
)

var (
	modes    = []string{"twoway", "oneway-incremental", "oneway-mirror"}
	policies = []string{"interactive", "newest-wins", "backup", "src-wins", "dst-wins"}
)

// Message types for Bubble Tea
type ScanResultMsg struct {
	FilesA   map[string]sync.FileInfo
	FilesB   map[string]sync.FileInfo
	DbStates map[string]db.FileState
	Err      error
}

type ProgressMsg struct {
	Index int
	Path  string
}

type ProgressErrorMsg struct {
	Path string
	Err  error
}

type SyncDoneMsg struct{}

type ErrorMsg struct {
	Err error
}

// Model defines the state of our TUI application.
type Model struct {
	ConfigPath string
	DbPath     string
	State      State
	Err        error
	program    *tea.Program

	// Config management
	Cfg          *config.Config
	SelectedPair int // Index of selected pair in Cfg.SyncPairs for Main Menu

	// Form inputs (Add/Edit)
	FormIsEditing     bool
	FormEditPairIndex int
	NameInput         textinput.Model
	SrcInput          textinput.Model
	DstInput          textinput.Model
	ExcludeInput      textinput.Model
	FormFocusIndex    int // 0: Name, 1: Src, 2: Dst, 3: Exclude, 4: Mode, 5: Policy, 6: Save, 7: Cancel
	FormModeIndex     int
	FormPolicyIndex   int
	FormError         string

	// Active Sync Pair
	Pair     config.SyncPair

	// Scanned file metadata
	FilesA   map[string]sync.FileInfo
	FilesB   map[string]sync.FileInfo
	DbStates map[string]db.FileState

	// Action plan
	Actions          []sync.SyncAction
	Conflicts        []int // Indices of conflicting actions in Actions list
	SelectedConflict int   // Current index in the Conflicts slice
	Resolutions      map[int]string // map from Action index to resolution choice ("copy_a_to_b", "copy_b_to_a", "backup", "skip")

	// Running progress
	CurrentActionIndex int
	CurrentFile        string
	Errors             []string
}

// Style definitions using Lipgloss
var (
	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#5F5FDF")).
			Padding(0, 1).
			MarginBottom(1)

	headerStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#87D7FF"))

	successStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#4E9A06")).
			Bold(true)

	warningStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#D3D7CF")).
			Background(lipgloss.Color("#C4A000")).
			Bold(true).
			Padding(0, 1)

	errorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CC0000")).
			Bold(true)

	highlightStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF87D7")).
			Bold(true)

	selectedStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#000000")).
			Background(lipgloss.Color("#5F5FDF")).
			Bold(true).
			Padding(0, 1)

	unselectedStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#D3D7CF"))

	borderStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#5F5FDF")).
			Padding(1, 2)

	focusedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF87D7"))
	normalStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#D3D7CF"))
)

// NewModel initializes the TUI model.
func NewModel(cfg *config.Config, configPath, dbPath string) *Model {
	m := &Model{
		Cfg:         cfg,
		ConfigPath:  configPath,
		DbPath:      dbPath,
		State:       StateMainMenu,
		Resolutions: make(map[int]string),
	}

	// Initialize form inputs
	m.NameInput = textinput.New()
	m.NameInput.Placeholder = "Sync pair name"
	m.NameInput.CharLimit = 32
	m.NameInput.Width = 30

	m.SrcInput = textinput.New()
	m.SrcInput.Placeholder = "/path/to/folder/A"
	m.SrcInput.Width = 50

	m.DstInput = textinput.New()
	m.DstInput.Placeholder = "/path/to/folder/B"
	m.DstInput.Width = 50

	m.ExcludeInput = textinput.New()
	m.ExcludeInput.Placeholder = ".git, *.tmp, .DS_Store (comma-separated)"
	m.ExcludeInput.Width = 50

	return m
}

// SetProgram saves a reference to the Bubble Tea program.
func (m *Model) SetProgram(p *tea.Program) {
	m.program = p
}

// Init triggers initial commands.
func (m *Model) Init() tea.Cmd {
	if m.State == StateScanning {
		return m.scanCmd
	}
	return textinput.Blink
}

// scanCmd scans folders and loads DB states in the background.
func (m *Model) scanCmd() tea.Msg {
	filesA, err := sync.ScanDirectory(m.Pair.Src, m.Pair.Exclude)
	if err != nil {
		return ScanResultMsg{Err: fmt.Errorf("failed to scan source: %w", err)}
	}

	filesB, err := sync.ScanDirectory(m.Pair.Dst, m.Pair.Exclude)
	if err != nil {
		return ScanResultMsg{Err: fmt.Errorf("failed to scan destination: %w", err)}
	}

	var dbStates map[string]db.FileState
	if m.Pair.Mode == "twoway" {
		conn, err := db.InitDB(m.DbPath)
		if err != nil {
			return ScanResultMsg{Err: fmt.Errorf("failed to open database: %w", err)}
		}
		defer conn.Close()

		states, err := db.GetFileStates(conn, m.Pair.Name)
		if err != nil {
			return ScanResultMsg{Err: fmt.Errorf("failed to query file states: %w", err)}
		}
		dbStates = states
	}

	return ScanResultMsg{
		FilesA:   filesA,
		FilesB:   filesB,
		DbStates: dbStates,
	}
}

// Update handles terminal keypresses and messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Global quit command
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}

		switch m.State {
		case StateMainMenu:
			switch msg.String() {
			case "q":
				return m, tea.Quit
			case "up", "k":
				if m.SelectedPair > 0 {
					m.SelectedPair--
				}
			case "down", "j":
				if m.SelectedPair < len(m.Cfg.SyncPairs)-1 {
					m.SelectedPair++
				}
			case "enter":
				if len(m.Cfg.SyncPairs) > 0 {
					m.Pair = m.Cfg.SyncPairs[m.SelectedPair]
					m.State = StateScanning
					m.Resolutions = make(map[int]string)
					m.Conflicts = nil
					m.Actions = nil
					m.Errors = nil
					return m, m.scanCmd
				}
			case "a":
				// Add pair
				m.State = StateForm
				m.FormIsEditing = false
				m.FormFocusIndex = 0
				m.FormError = ""
				m.NameInput.SetValue("")
				m.SrcInput.SetValue("")
				m.DstInput.SetValue("")
				m.ExcludeInput.SetValue(".git, *.tmp, .DS_Store")
				m.FormModeIndex = 0
				m.FormPolicyIndex = 0
				m.NameInput.Focus()
			case "e":
				// Edit selected pair
				if len(m.Cfg.SyncPairs) > 0 {
					p := m.Cfg.SyncPairs[m.SelectedPair]
					m.State = StateForm
					m.FormIsEditing = true
					m.FormEditPairIndex = m.SelectedPair
					m.FormFocusIndex = 0
					m.FormError = ""
					m.NameInput.SetValue(p.Name)
					m.SrcInput.SetValue(p.Src)
					m.DstInput.SetValue(p.Dst)
					m.ExcludeInput.SetValue(strings.Join(p.Exclude, ", "))

					// Set selection indices
					m.FormModeIndex = 0
					for idx, v := range modes {
						if v == p.Mode {
							m.FormModeIndex = idx
							break
						}
					}
					m.FormPolicyIndex = 0
					for idx, v := range policies {
						if v == p.ConflictPolicy {
							m.FormPolicyIndex = idx
							break
						}
					}
					m.NameInput.Focus()
				}
			case "d":
				// Transition to delete confirmation
				if len(m.Cfg.SyncPairs) > 0 {
					m.State = StateConfirmDelete
				}
			}

		case StateConfirmDelete:
			switch msg.String() {
			case "y", "Y", "enter":
				// Perform deletion
				if len(m.Cfg.SyncPairs) > 0 {
					m.Cfg.SyncPairs = append(m.Cfg.SyncPairs[:m.SelectedPair], m.Cfg.SyncPairs[m.SelectedPair+1:]...)
					_ = config.SaveConfig(m.ConfigPath, m.Cfg)
					if m.SelectedPair >= len(m.Cfg.SyncPairs) && len(m.Cfg.SyncPairs) > 0 {
						m.SelectedPair = len(m.Cfg.SyncPairs) - 1
					}
				}
				m.State = StateMainMenu
			case "n", "N", "esc":
				m.State = StateMainMenu
			}

		case StateForm:
			switch msg.String() {
			case "esc":
				m.State = StateMainMenu
				return m, nil
			case "tab", "down":
				m.FormFocusIndex = (m.FormFocusIndex + 1) % 8
				m.updateFormFocus()
			case "shift+tab", "up":
				m.FormFocusIndex = (m.FormFocusIndex - 1 + 8) % 8
				m.updateFormFocus()
			case "left", "h":
				if m.FormFocusIndex == 4 { // Mode
					m.FormModeIndex = (m.FormModeIndex - 1 + len(modes)) % len(modes)
				} else if m.FormFocusIndex == 5 { // Policy
					m.FormPolicyIndex = (m.FormPolicyIndex - 1 + len(policies)) % len(policies)
				}
			case "right", "l":
				if m.FormFocusIndex == 4 { // Mode
					m.FormModeIndex = (m.FormModeIndex + 1) % len(modes)
				} else if m.FormFocusIndex == 5 { // Policy
					m.FormPolicyIndex = (m.FormPolicyIndex + 1) % len(policies)
				}
			case "enter":
				if m.FormFocusIndex == 6 { // Save
					if err := m.saveForm(); err == nil {
						m.State = StateMainMenu
					}
				} else if m.FormFocusIndex == 7 { // Cancel
					m.State = StateMainMenu
				}
			}

			// Update active input model
			var cmd tea.Cmd
			if m.FormFocusIndex == 0 {
				m.NameInput, cmd = m.NameInput.Update(msg)
				cmds = append(cmds, cmd)
			} else if m.FormFocusIndex == 1 {
				m.SrcInput, cmd = m.SrcInput.Update(msg)
				cmds = append(cmds, cmd)
			} else if m.FormFocusIndex == 2 {
				m.DstInput, cmd = m.DstInput.Update(msg)
				cmds = append(cmds, cmd)
			} else if m.FormFocusIndex == 3 {
				m.ExcludeInput, cmd = m.ExcludeInput.Update(msg)
				cmds = append(cmds, cmd)
			}

		case StateReviewPlan:
			if msg.String() == "enter" {
				m.State = StateSyncing
				m.startSyncing()
				return m, nil
			} else if msg.String() == "esc" {
				m.State = StateMainMenu
			}

		case StateResolveConflicts:
			if len(m.Conflicts) == 0 {
				m.State = StateReviewPlan
				return m, nil
			}

			currActionIdx := m.Conflicts[m.SelectedConflict]

			switch msg.String() {
			case "esc":
				m.State = StateMainMenu
			case "up", "k":
				if m.SelectedConflict > 0 {
					m.SelectedConflict--
				}
			case "down", "j":
				if m.SelectedConflict < len(m.Conflicts)-1 {
					m.SelectedConflict++
				}
			case "1", "a":
				m.Resolutions[currActionIdx] = "copy_a_to_b"
			case "2", "b":
				m.Resolutions[currActionIdx] = "copy_b_to_a"
			case "3", "r":
				m.Resolutions[currActionIdx] = "backup"
			case "4", "s":
				m.Resolutions[currActionIdx] = "skip"
			case "enter":
				allResolved := true
				for _, idx := range m.Conflicts {
					if _, ok := m.Resolutions[idx]; !ok {
						allResolved = false
						break
					}
				}
				if allResolved {
					m.State = StateReviewPlan
				}
			}

		case StateFinished, StateError:
			if msg.String() == "enter" || msg.String() == "esc" {
				m.State = StateMainMenu
			}
		}

	case ScanResultMsg:
		if msg.Err != nil {
			m.State = StateError
			m.Err = msg.Err
			return m, nil
		}

		m.FilesA = msg.FilesA
		m.FilesB = msg.FilesB
		m.DbStates = msg.DbStates

		m.Actions = sync.Compare(m.Pair, m.FilesA, m.FilesB, m.DbStates)

		m.Conflicts = nil
		m.SelectedConflict = 0
		m.Resolutions = make(map[int]string)
		for i, action := range m.Actions {
			if action.Op == sync.OpConflict {
				m.Conflicts = append(m.Conflicts, i)
			}
		}

		if len(m.Conflicts) > 0 {
			m.State = StateResolveConflicts
		} else if len(m.Actions) > 0 {
			m.State = StateReviewPlan
		} else {
			m.State = StateFinished
		}

	case ProgressMsg:
		m.CurrentActionIndex = msg.Index
		m.CurrentFile = msg.Path

	case ProgressErrorMsg:
		m.Errors = append(m.Errors, fmt.Sprintf("File %s: %v", msg.Path, msg.Err))

	case SyncDoneMsg:
		m.State = StateFinished

	case ErrorMsg:
		m.State = StateError
		m.Err = msg.Err
	}

	return m, tea.Batch(cmds...)
}

func (m *Model) updateFormFocus() {
	m.NameInput.Blur()
	m.SrcInput.Blur()
	m.DstInput.Blur()
	m.ExcludeInput.Blur()

	switch m.FormFocusIndex {
	case 0:
		m.NameInput.Focus()
	case 1:
		m.SrcInput.Focus()
	case 2:
		m.DstInput.Focus()
	case 3:
		m.ExcludeInput.Focus()
	}
}

func (m *Model) saveForm() error {
	name := strings.TrimSpace(m.NameInput.Value())
	src := strings.TrimSpace(m.SrcInput.Value())
	dst := strings.TrimSpace(m.DstInput.Value())

	if name == "" {
		m.FormError = "Name cannot be empty."
		return fmt.Errorf("empty name")
	}
	if src == "" || dst == "" {
		m.FormError = "Paths cannot be empty."
		return fmt.Errorf("empty path")
	}

	// Validate directories exist and are folders
	fiSrc, err := os.Stat(src)
	if err != nil {
		m.FormError = fmt.Sprintf("Source folder A does not exist: %s", src)
		return err
	}
	if !fiSrc.IsDir() {
		m.FormError = fmt.Sprintf("Source folder A is not a directory: %s", src)
		return fmt.Errorf("src is not a dir")
	}

	fiDst, err := os.Stat(dst)
	if err != nil {
		m.FormError = fmt.Sprintf("Destination folder B does not exist: %s", dst)
		return err
	}
	if !fiDst.IsDir() {
		m.FormError = fmt.Sprintf("Destination folder B is not a directory: %s", dst)
		return fmt.Errorf("dst is not a dir")
	}

	// Convert paths to absolute paths
	srcAbs, _ := filepath.Abs(src)
	dstAbs, _ := filepath.Abs(dst)

	// Parse excludes
	var excludes []string
	for _, part := range strings.Split(m.ExcludeInput.Value(), ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			excludes = append(excludes, trimmed)
		}
	}

	newPair := config.SyncPair{
		Name:           name,
		Src:            srcAbs,
		Dst:            dstAbs,
		Mode:           modes[m.FormModeIndex],
		ConflictPolicy: policies[m.FormPolicyIndex],
		Exclude:        excludes,
	}

	if m.FormIsEditing {
		m.Cfg.SyncPairs[m.FormEditPairIndex] = newPair
	} else {
		// Check for duplicate names
		for _, p := range m.Cfg.SyncPairs {
			if p.Name == name {
				m.FormError = fmt.Sprintf("Sync pair '%s' already exists.", name)
				return fmt.Errorf("duplicate name")
			}
		}
		m.Cfg.SyncPairs = append(m.Cfg.SyncPairs, newPair)
	}

	// Save to config.yaml
	if err := config.SaveConfig(m.ConfigPath, m.Cfg); err != nil {
		m.FormError = fmt.Sprintf("Failed to save config: %v", err)
		return err
	}

	return nil
}

// startSyncing runs background synchronization.
func (m *Model) startSyncing() {
	go func(p *tea.Program, actions []sync.SyncAction, pair config.SyncPair, dbPath string, resolutions map[int]string) {
		var conn *sql.DB
		var err error
		if pair.Mode == "twoway" {
			conn, err = db.InitDB(dbPath)
			if err != nil {
				p.Send(ErrorMsg{Err: err})
				return
			}
			defer conn.Close()
		}

		var tx *sql.Tx
		var dbTarget db.DBExecer = conn
		if conn != nil {
			tx, err = conn.Begin()
			if err != nil {
				p.Send(ErrorMsg{Err: fmt.Errorf("failed to start database transaction: %w", err)})
				return
			}
			dbTarget = tx
			defer tx.Rollback() // Rollback is a no-op if transaction has already been committed
		}

		for idx, action := range actions {
			p.Send(ProgressMsg{
				Index: idx,
				Path:  action.RelPath,
			})

			if action.Op == sync.OpConflict {
				choice := resolutions[idx]
				switch choice {
				case "copy_a_to_b":
					action.Op = sync.OpCopyAToB
				case "copy_b_to_a":
					action.Op = sync.OpCopyBToA
				case "backup":
					action.Op = sync.OpConflict
					pair.ConflictPolicy = "backup"
				case "skip":
					continue
				}
			}

			err := sync.ExecuteAction(dbTarget, pair, action)
			if err != nil {
				p.Send(ProgressErrorMsg{
					Path: action.RelPath,
					Err:  err,
				})
			}
		}

		if tx != nil {
			if err := tx.Commit(); err != nil {
				p.Send(ErrorMsg{Err: fmt.Errorf("failed to commit database transaction: %w", err)})
				return
			}
		}

		p.Send(SyncDoneMsg{})
	}(m.program, m.Actions, m.Pair, m.DbPath, m.Resolutions)
}

// View renders TUI panels.
func (m *Model) View() string {
	var s strings.Builder

	// Top Banner
	s.WriteString(titleStyle.Render(" SimpleSync — Local Folder Sync Manager ") + "\n\n")

	switch m.State {
	case StateMainMenu:
		s.WriteString(headerStyle.Render("📁 Configured Sync Pairs:") + "\n\n")
		if len(m.Cfg.SyncPairs) == 0 {
			s.WriteString("   (No sync pairs configured yet)\n\n")
		} else {
			for idx, pair := range m.Cfg.SyncPairs {
				prefix := "  "
				line := fmt.Sprintf("%s [%s] %s <-> %s", pair.Name, pair.Mode, pair.Src, pair.Dst)
				if idx == m.SelectedPair {
					prefix = "> "
					s.WriteString(selectedStyle.Render(prefix+line) + "\n")
				} else {
					s.WriteString(unselectedStyle.Render(prefix+line) + "\n")
				}
			}
			s.WriteString("\n")
		}

		s.WriteString(" " + highlightStyle.Render("Commands:") + "\n")
		s.WriteString("   [Enter] Run Sync on Selected\n")
		s.WriteString("   [a]     Add new sync pair\n")
		s.WriteString("   [e]     Edit selected sync pair\n")
		s.WriteString("   [d]     Delete selected sync pair\n")
		s.WriteString("   [q]     Quit Manager\n")

	case StateForm:
		title := "➕ Add New Sync Pair"
		if m.FormIsEditing {
			title = "✏️ Edit Sync Pair"
		}
		s.WriteString(headerStyle.Render(title) + "\n\n")

		// Render Name
		nameLabel := "Pair Name:   "
		if m.FormFocusIndex == 0 {
			s.WriteString(focusedStyle.Render(nameLabel) + m.NameInput.View() + "\n")
		} else {
			s.WriteString(normalStyle.Render(nameLabel) + m.NameInput.View() + "\n")
		}

		// Render Src
		srcLabel := "Folder A:    "
		if m.FormFocusIndex == 1 {
			s.WriteString(focusedStyle.Render(srcLabel) + m.SrcInput.View() + "\n")
		} else {
			s.WriteString(normalStyle.Render(srcLabel) + m.SrcInput.View() + "\n")
		}

		// Render Dst
		dstLabel := "Folder B:    "
		if m.FormFocusIndex == 2 {
			s.WriteString(focusedStyle.Render(dstLabel) + m.DstInput.View() + "\n")
		} else {
			s.WriteString(normalStyle.Render(dstLabel) + m.DstInput.View() + "\n")
		}

		// Render Exclude patterns
		excludeLabel := "Exclude:     "
		if m.FormFocusIndex == 3 {
			s.WriteString(focusedStyle.Render(excludeLabel) + m.ExcludeInput.View() + "\n")
		} else {
			s.WriteString(normalStyle.Render(excludeLabel) + m.ExcludeInput.View() + "\n")
		}

		// Render Mode Selector
		modeLabel := "Sync Mode:   "
		var modeOptions strings.Builder
		for idx, v := range modes {
			if idx == m.FormModeIndex {
				modeOptions.WriteString(focusedStyle.Render(fmt.Sprintf("[%s]", v)) + " ")
			} else {
				modeOptions.WriteString(normalStyle.Render(v) + " ")
			}
		}
		if m.FormFocusIndex == 4 {
			s.WriteString(focusedStyle.Render(modeLabel) + modeOptions.String() + " (Use Left/Right to change)\n")
		} else {
			s.WriteString(normalStyle.Render(modeLabel) + modeOptions.String() + "\n")
		}

		// Render Conflict Policy
		policyLabel := "Conflict:    "
		var policyOptions strings.Builder
		for idx, v := range policies {
			if idx == m.FormPolicyIndex {
				policyOptions.WriteString(focusedStyle.Render(fmt.Sprintf("[%s]", v)) + " ")
			} else {
				policyOptions.WriteString(normalStyle.Render(v) + " ")
			}
		}
		if m.FormFocusIndex == 5 {
			s.WriteString(focusedStyle.Render(policyLabel) + policyOptions.String() + " (Use Left/Right to change)\n")
		} else {
			s.WriteString(normalStyle.Render(policyLabel) + policyOptions.String() + "\n")
		}

		s.WriteString("\n")

		// Buttons
		saveBtn := "[ Save ]"
		cancelBtn := "[ Cancel ]"
		if m.FormFocusIndex == 6 {
			s.WriteString(selectedStyle.Render(saveBtn) + "    " + normalStyle.Render(cancelBtn) + "\n")
		} else if m.FormFocusIndex == 7 {
			s.WriteString(normalStyle.Render(saveBtn) + "    " + selectedStyle.Render(cancelBtn) + "\n")
		} else {
			s.WriteString(normalStyle.Render(saveBtn) + "    " + normalStyle.Render(cancelBtn) + "\n")
		}

		if m.FormError != "" {
			s.WriteString("\n" + errorStyle.Render("⚠️ Error: "+m.FormError) + "\n")
		}

		s.WriteString("\n Use [Tab/Up/Down] to navigate. [Esc] to cancel.\n")

	case StateConfirmDelete:
		pair := m.Cfg.SyncPairs[m.SelectedPair]
		s.WriteString(warningStyle.Render("⚠️ CONFIRM DELETE ") + "\n\n")
		s.WriteString(fmt.Sprintf(" Are you sure you want to delete the sync pair '%s'?\n", pair.Name))
		s.WriteString(" (This will only remove the configuration, your files will not be touched.)\n\n")
		s.WriteString(" Press " + errorStyle.Render("[y]") + " or " + errorStyle.Render("[Enter]") + " to delete.\n")
		s.WriteString(" Press " + successStyle.Render("[n]") + " or " + successStyle.Render("[Esc]") + " to cancel.\n")

	case StateScanning:
		s.WriteString(" 🔍 " + highlightStyle.Render("Scanning directories...") + "\n")
		s.WriteString(fmt.Sprintf(" Source:      %s\n", m.Pair.Src))
		s.WriteString(fmt.Sprintf(" Destination: %s\n", m.Pair.Dst))

	case StateResolveConflicts:
		s.WriteString(warningStyle.Render(" CONFLICTS DETECTED ") + " Please resolve each conflict below:\n\n")
		s.WriteString(" Use [up/down] to select, then press:\n")
		s.WriteString("   [1/a] Use A's version\n")
		s.WriteString("   [2/b] Use B's version\n")
		s.WriteString("   [3/r] Keep both (Rename/Backup)\n")
		s.WriteString("   [4/s] Skip this file\n\n")

		var conflictList strings.Builder
		for idx, actionIdx := range m.Conflicts {
			action := m.Actions[actionIdx]
			choice, resolved := m.Resolutions[actionIdx]

			status := "🔴 Unresolved"
			if resolved {
				switch choice {
				case "copy_a_to_b":
					status = "🔵 Keep A"
				case "copy_b_to_a":
					status = "🟢 Keep B"
				case "backup":
					status = "🟡 Backup Both"
				case "skip":
					status = "⚪ Skipped"
				}
			}

			line := fmt.Sprintf("  %s -> A: (size %d) | B: (size %d) [%s]",
				action.RelPath,
				action.SrcFile.Size,
				action.DstFile.Size,
				status,
			)

			if idx == m.SelectedConflict {
				conflictList.WriteString(selectedStyle.Render(line) + "\n")
			} else {
				conflictList.WriteString(unselectedStyle.Render(line) + "\n")
			}
		}
		s.WriteString(borderStyle.Render(conflictList.String()) + "\n")

		unresolvedCount := 0
		for _, idx := range m.Conflicts {
			if _, ok := m.Resolutions[idx]; !ok {
				unresolvedCount++
			}
		}

		if unresolvedCount > 0 {
			s.WriteString(fmt.Sprintf(" %d conflicts remaining.\n", unresolvedCount))
		} else {
			s.WriteString(" 🎉 " + successStyle.Render("All conflicts resolved! Press [Enter] to review the plan.") + "\n")
		}

		s.WriteString("\n Press [Esc] to return to Main Menu.\n")

	case StateReviewPlan:
		s.WriteString(headerStyle.Render("📝 Review Sync Plan") + "\n\n")

		var copiesToB, copiesToA, deletes []string
		for idx, action := range m.Actions {
			op := action.Op
			if op == sync.OpConflict {
				choice := m.Resolutions[idx]
				switch choice {
				case "copy_a_to_b":
					op = sync.OpCopyAToB
				case "copy_b_to_a":
					op = sync.OpCopyBToA
				case "backup":
					op = sync.OpCopyAToB
				case "skip":
					continue
				}
			}

			switch op {
			case sync.OpCopyAToB:
				copiesToB = append(copiesToB, action.RelPath)
			case sync.OpCopyBToA:
				copiesToA = append(copiesToA, action.RelPath)
			case sync.OpDeleteA, sync.OpDeleteB:
				deletes = append(deletes, action.RelPath)
			}
		}

		s.WriteString(fmt.Sprintf(" 🔼 Copy A → B (%d files):\n", len(copiesToB)))
		printSummaryLines(&s, copiesToB, 5)

		s.WriteString(fmt.Sprintf("\n 🔽 Copy B → A (%d files):\n", len(copiesToA)))
		printSummaryLines(&s, copiesToA, 5)

		s.WriteString(fmt.Sprintf("\n ❌ Deletions (%d files):\n", len(deletes)))
		printSummaryLines(&s, deletes, 5)

		s.WriteString("\n Ready to sync. Press " + successStyle.Render("[Enter]") + " to start or " + errorStyle.Render("[Esc]") + " to return to Menu.\n")

	case StateSyncing:
		s.WriteString(" ⏳ " + highlightStyle.Render("Syncing files in progress...") + "\n\n")

		total := len(m.Actions)
		current := m.CurrentActionIndex + 1
		if total == 0 {
			total = 1
		}
		pct := float64(current) / float64(total)

		width := 40
		filled := int(pct * float64(width))
		bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)

		s.WriteString(fmt.Sprintf(" Progress: [%s] %.0f%% (%d/%d)\n", bar, pct*100, current, total))
		s.WriteString(fmt.Sprintf(" Current:  %s\n", m.CurrentFile))

		if len(m.Errors) > 0 {
			s.WriteString(fmt.Sprintf("\n %s Errors occurred:\n", errorStyle.Render(fmt.Sprintf("%d", len(m.Errors)))))
			printSummaryLines(&s, m.Errors, 3)
		}

	case StateFinished:
		s.WriteString(" 🎉 " + successStyle.Render("Synchronization completed successfully!") + "\n\n")
		if len(m.Errors) > 0 {
			s.WriteString(warningStyle.Render(" WARNING ") + fmt.Sprintf(" Completed with %d errors:\n", len(m.Errors)))
			printSummaryLines(&s, m.Errors, 10)
			s.WriteString("\n")
		}
		s.WriteString(" Press " + highlightStyle.Render("[Enter]") + " to return to Main Menu.\n")

	case StateError:
		s.WriteString(" ❌ " + errorStyle.Render("Critical Error occurred:") + "\n\n")
		s.WriteString(m.Err.Error() + "\n\n")
		s.WriteString(" Press [Enter] to return to Main Menu.\n")
	}

	return s.String()
}

func printSummaryLines(s *strings.Builder, items []string, max int) {
	if len(items) == 0 {
		s.WriteString("   (none)\n")
		return
	}
	for i := 0; i < len(items) && i < max; i++ {
		s.WriteString(fmt.Sprintf("   - %s\n", items[i]))
	}
	if len(items) > max {
		s.WriteString(fmt.Sprintf("   ... and %d more files\n", len(items)-max))
	}
}

// RunTUI launches the Bubble Tea interactive sync program.
func RunTUI(configPath string, dbPath string, preSelectedPairName string) error {
	// Set log output to null or a file so it doesn't corrupt terminal UI output
	f, err := os.OpenFile("simplesync.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0666)
	if err == nil {
		log.SetOutput(f)
		defer f.Close()
	} else {
		log.SetOutput(io.Discard)
	}

	// Load config. If config doesn't exist, create an empty one
	var cfg *config.Config
	cfg, err = config.LoadConfig(configPath)
	if err != nil {
		cfg = &config.Config{SyncPairs: []config.SyncPair{}}
	}

	m := NewModel(cfg, configPath, dbPath)

	// If preselected, skip main menu and jump straight to scanning
	if preSelectedPairName != "" {
		var found bool
		for _, pair := range cfg.SyncPairs {
			if pair.Name == preSelectedPairName {
				m.Pair = pair
				m.State = StateScanning
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("sync pair '%s' not found in config", preSelectedPairName)
		}
	}

	p := tea.NewProgram(m)
	m.SetProgram(p)

	_, err = p.Run()
	return err
}
