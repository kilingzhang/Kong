package sidebar

import (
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
	SearchPendingFocus    bool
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
	ProjectFilterOpen         bool
	ProjectFilterQuery        string
	ProjectFilterPendingFocus bool
	ProjectFilterHighlight    int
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
	// SidebarRefreshing shows the sign of a refresh the user pulled for.
	SidebarRefreshing      bool
	SidebarRefreshSeq      uint64
	SidebarRefreshInFlight bool
	Triage                 DesktopTriageState
	phonePager             kit.PhonePager
	phonePulse             phonePulse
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
	SessionIDsSnapshot []string
}

// SettleReadConfirmState holds the batch settle-read confirmation dialog state.
type SettleReadConfirmState struct {
	Open bool
	IDs  []string
}

// PaletteState owns the quick palette and the Decision Deck.
type PaletteState struct {
	PaletteOpen           bool
	PaletteQuery          string
	PaletteHighlight      int
	PalettePreferCommands bool
	PalettePendingFocus   bool
	DecisionDeck          DecisionDeckState
	found                 paletteFound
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

// paletteKey is all that the entries of the quick palette depend on.
type paletteKey struct {
	query, locale                            string
	commandsFirst, creation, dark, semantic  bool
	index, changes, gateways, search, tasks  uint64
	sessions, projects, windows, blocks      int
	activeWindow, activeBlock, activeSession string
	scope                                    agentproto.SessionSearchScope
	openedBy                                 string
	halfMinute                               int64
}

// paletteFound is what the quick palette found last.
type paletteFound struct {
	valid    bool
	key      paletteKey
	sections []PaletteSection
	flat     []PaletteEntry
}
