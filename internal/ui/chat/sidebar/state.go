package sidebar

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// SearchState owns sidebar search, inline rename, project filter, and machine filter state.
type SearchState struct {
	SelectedProjectID     string
	SelectedProjectAuto   bool
	RenamingSessionID     string
	RenamingSessionSource string
	RenameOriginalTitle   string
	RenameDraft           string
	SearchHighlightIdx    int
	SearchHandle          ui.Handle
	SearchPendingFocus    bool
	// SearchShown is the match scrolled into view as the highlight moved to it,
	// and SearchShownQuery is the query it was found under.
	SearchShown      string
	SearchShownQuery string
	// SessionScope widens search from running work to settled and archived sessions.
	SessionScope agentproto.SessionSearchScope
	// OpenedBy narrows search to the chats of the user or to those that agents
	// opened, one of the OpenedBy constants.
	OpenedBy string
	// SemanticDisabled turns off the optional SystemOne relevance pass. Semantic
	// search is on by default whenever the node has a working SystemOne provider.
	SemanticDisabled          bool
	ProjectFilterIDs          map[string]bool
	MachineFilterIDs          map[string]bool
	MachineFilterPicking      bool
	MachineFilterSwipe        ui.Point // how far a finger has pulled that choice aside
	ProjectFilterOpen         bool
	ProjectFilterQuery        string
	SidebarHeaderHandle       ui.Handle
	ProjectFilterBtnHandle    ui.Handle
	ProjectFilterSearchHandle ui.Handle
	ProjectFilterPendingFocus bool
	ProjectFilterHighlight    int
	ProjectFilterOpenedAt     time.Time
	// ProjectFilterShown scrolls the highlighted row into view as the highlight moves to it.
	ProjectFilterShown      string
	ProjectFilterShownQuery string
	// PhonePage is the page the phone's Sessions tab shows.
	PhonePage kit.PhoneSessionPage
}

// ResetProjectFilterSearch clears the project-filter query and keyboard highlight.
func (s *SearchState) ResetProjectFilterSearch() {
	if s == nil {
		return
	}
	s.ProjectFilterQuery = ""
	s.ProjectFilterHighlight = -1
	s.ProjectFilterShown = ""
}

// SidebarDragState tracks active in-sidebar session drag-and-drop and spring-loaded folder expansion.
type SidebarDragState struct {
	SessionID     string
	SourceRootID  string
	HoverTargetID string
	HoverSince    time.Time
}

// DesktopStatusFilter selects which focus pill is active in the desktop sidebar.
type DesktopStatusFilter uint8

const (
	DesktopFilterAll DesktopStatusFilter = iota
	DesktopFilterAttention
	DesktopFilterRunning
)

// SidebarGroupMode selects how active desktop sidebar sessions are grouped.
type SidebarGroupMode uint8

const (
	SidebarGroupByStatus SidebarGroupMode = iota
	SidebarGroupByProject
)

// DrawerToggleState captures an optional user override over automatic drawer behavior.
type DrawerToggleState uint8

const (
	DrawerAuto DrawerToggleState = iota
	DrawerExpanded
	DrawerCollapsed
)

// DesktopTriageState owns desktop sidebar triage filters, grouping, density, and collapse maps.
type DesktopTriageState struct {
	Filter           DesktopStatusFilter
	GroupMode        SidebarGroupMode
	PinnedToggle     DrawerToggleState
	CompactRows      bool
	HideIdle         bool
	ProjectCollapsed map[string]bool
}

// SidebarHoverCardState tracks pointer dwell, bridge grace across the anchor gap, and inline card hover.
type SidebarHoverCardState struct {
	SessionID   string
	Since       time.Time
	CloseAt     time.Time
	Anchor      ui.Handle
	CardHovered bool
	RowHovered  bool
	// Pressed is set while the pointer is still on a row it has pressed: the user
	// is with the chat that opened, and a card would lie over it.
	Pressed bool
}

// ShelfState owns sidebar shelf drawer expansion, scroll positions, hover card, and cache state.
type ShelfState struct {
	WorkingExpanded         bool
	ScheduledExpanded       bool
	OlderExpanded           bool
	SettledExpanded         bool
	FamilyExpanded          map[string]bool
	LastAutoExpandedChildID string
	SidebarRecentSessionID  string
	SidebarRecentPosition   int
	// LiftedFamilyID is the open thread's family shown in Recents instead of
	// a folded drawer; see KeepActiveFamilyOutOfFoldedDrawers.
	LiftedFamilyID            string
	KeepActiveUnreadSessionID string
	SidebarListScroll         ui.ScrollState
	SidebarSearchScroll       ui.ScrollState
	SidebarBucketsCache       BucketsCacheState
	HoveredSessionID          string
	HoveredProjectID          string
	HoverCard                 SidebarHoverCardState
	SidebarRefresh            ui.RefreshState
	SidebarRefreshSeq         uint64
	SidebarRefreshInFlight    bool
	Drag                      SidebarDragState
	Triage                    DesktopTriageState
	virtTopsBuf               []float32
	virtHeightsBuf            []float32
	phonePager                kit.PhonePager
	phonePulse                phonePulse
}

// BucketsCacheState caches computed sidebar shelf buckets between unchanged renders.
type BucketsCacheState struct {
	Valid              bool
	Sig                uint64
	AgeMinute          int64
	Working            []agentproto.Session
	Pinned             []agentproto.Session
	Recents            []agentproto.Session
	Scheduled          []agentproto.Session
	Older              []agentproto.Session
	Settled            []agentproto.Session
	WorkingFamilies    []SessionFamily
	PinnedFamilies     []SessionFamily
	RecentsAllFamilies []SessionFamily
	RecentsFamilies    []SessionFamily
	ScheduledFamilies  []SessionFamily
	OlderFamilies      []SessionFamily
	SettledFamilies    []SessionFamily
	AnyRunning         bool
	// The buckets with the open thread's family moved out of a folded
	// drawer, cached so a running thread does not copy them every frame.
	LiftKey     liftedFamilyKey
	LiftWorking []SessionFamily
	LiftRecents []SessionFamily
	LiftOlder   []SessionFamily
}

// DecisionDeckState holds UI state for the standalone modal Decision Deck overlay.
type DecisionDeckState struct {
	Open               bool
	SelectedID         string
	SteerDraft         string
	ReplyDraft         string
	ModelPickerOpen    bool
	RulesExpanded      bool
	SteerHandle        ui.Handle
	ReplyHandle        ui.Handle
	Scroll             ui.ScrollState
	SessionIDsSnapshot []string
}

// SettleReadConfirmState holds the batch settle-read confirmation dialog state.
type SettleReadConfirmState struct {
	Open   bool
	IDs    []string
	Cancel ui.Handle
}

// PaletteState owns quick-palette open/query/scroll/cache and decision-deck overlay state.
type PaletteState struct {
	PaletteScroll         ui.ScrollState
	PaletteCache          QuickPaletteCacheState
	PaletteOpen           bool
	PaletteQuery          string
	PaletteHighlight      int
	PalettePreferCommands bool
	PaletteInputHandle    ui.Handle
	PalettePendingFocus   bool
	PaletteShown          string
	PaletteShownQuery     string
	DecisionDeck          DecisionDeckState
}

// PaletteEntryKind classifies rows displayed inside the quick palette.
type PaletteEntryKind int

const (
	PaletteEntryCommand PaletteEntryKind = iota
	PaletteEntrySession
	PaletteEntryProject
	PaletteEntryTerminal
	PaletteEntryTask
)

// PaletteEntry represents a single executable row in the quick palette.
type PaletteEntry struct {
	Key           string
	Kind          PaletteEntryKind
	Title         string
	sess          *agentproto.Session
	subtitle      string
	owner         string // what a helper works for
	projectName   string
	sessionCopyID string
	tag           string
	tooltip       string
	badge         string
	accent        bool
	active        bool
	running       bool
	danger        bool
	Run           func()
}

// PaletteSection groups palette entries under a section heading.
type PaletteSection struct {
	key     string
	title   string
	entries []PaletteEntry
}

type palVisualRow struct {
	isHeader bool
	secKey   string
	secTitle string
	entry    PaletteEntry
	flatIdx  int
	h        float32
}

// QuickPaletteCacheState caches built palette sections across identical frames.
type QuickPaletteCacheState struct {
	valid           bool
	query           string
	preferCommands  bool
	creationEnabled bool
	dark            bool
	locale          string
	indexRev        uint64
	indexMutSeq     uint64
	gwStateRev      uint64
	searchRev       uint64
	tasksRev        uint64
	searchScope     agentproto.SessionSearchScope
	searchOpenedBy  string
	semanticEnabled bool
	sessionCount    int
	projectCount    int
	windowCount     int
	blockCount      int
	activeWinID     string
	activeBlkID     string
	activeSessID    string
	ageMinute       int64
	Sections        []PaletteSection
	flat            []PaletteEntry
	vrowsTouch      bool
	vrows           []palVisualRow
}

// ProjectPickerProps configures the workspace/pane project picker popover or sheet.
type ProjectPickerProps struct {
	KeyID         string
	SheetTitle    string
	Selected      *string
	Open          *bool
	CurrentProjID string
	AttachFrom    ui.Anchor
	AttachTo      ui.Anchor
	OnOpenSheet   func()
	// OnRunElsewhere, when set, adds Run on Another Device… under the
	// projects; the picker closes before it runs.
	OnRunElsewhere func()
}
