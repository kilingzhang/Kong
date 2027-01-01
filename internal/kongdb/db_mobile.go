//go:build ios || android

package kongdb

// DB is a stub handle on mobile client builds, where kongd does not run locally.
type DB struct{}

func OpenStateDir(_ string) (*DB, error) { return nil, ErrUnsupported }
func OpenExistingStateDir(_ string) (*DB, bool, error) {
	return nil, false, ErrUnsupported
}
func Open(_ string) (*DB, error)           { return nil, ErrUnsupported }
func (db *DB) Path() string                { return "" }
func (db *DB) Clone() *DB                  { return nil }
func (db *DB) Close() error                { return nil }
func (db *DB) SetFailWritesForTest(_ bool) {}

func (db *DB) GetConfig(_ string) (ConfigRow, bool, error) {
	return ConfigRow{}, false, ErrUnsupported
}

func (db *DB) GetConfigJSON(_ string, _ any) (ConfigRow, bool, error) {
	return ConfigRow{}, false, ErrUnsupported
}

func (db *DB) PutConfig(_ ConfigRow) error { return ErrUnsupported }
func (db *DB) PutConfigJSON(_ string, _ int64, _ string, _ int64, _ any) error {
	return ErrUnsupported
}
func (db *DB) DeleteConfig(_ string) error { return ErrUnsupported }

func (db *DB) GetNodeIdentity() (NodeIdentity, bool, error) {
	return NodeIdentity{}, false, ErrUnsupported
}
func (db *DB) UpsertNodeIdentity(_ NodeIdentity) error { return ErrUnsupported }
func (db *DB) ListPeerNodes() ([]PeerNodeRow, error)   { return nil, ErrUnsupported }
func (db *DB) GetPeerNode(_ string) (PeerNodeRow, bool, error) {
	return PeerNodeRow{}, false, ErrUnsupported
}
func (db *DB) GetPeerNodeByHostID(_ string) (PeerNodeRow, bool, error) {
	return PeerNodeRow{}, false, ErrUnsupported
}
func (db *DB) UpsertPeerNode(_ PeerNodeRow) error              { return ErrUnsupported }
func (db *DB) ReplacePeerNodes(_ []PeerNodeRow) error          { return ErrUnsupported }
func (db *DB) DeletePeerNode(_ string) (bool, error)           { return false, ErrUnsupported }
func (db *DB) DeletePeerNodesBySource(_ string) (int64, error) { return 0, ErrUnsupported }
func (db *DB) ListDevices() ([]DeviceRow, error)               { return nil, ErrUnsupported }
func (db *DB) SaveDevices(_ []DeviceRow) error                 { return ErrUnsupported }
func (db *DB) LoadAgentStore() (AgentStoreState, error)        { return AgentStoreState{}, ErrUnsupported }
func (db *DB) SaveAgentStore(_ AgentStoreState) error          { return ErrUnsupported }
func (db *DB) SaveAgentSession(_ SessionRow, _ AgentStoreMeta, _ int64, _ bool) error {
	return ErrUnsupported
}
func (db *DB) DeleteAgentSession(_ string, _ AgentStoreMeta, _ int64) error {
	return ErrUnsupported
}
func (db *DB) SaveAgentStoreBackground(_ AgentStoreMeta, _ int64, _, _ []string) error {
	return ErrUnsupported
}
func (db *DB) SaveAgentStoreMeta(_ AgentStoreMeta, _ int64) error { return ErrUnsupported }
func (db *DB) ListDrafts() ([]DraftRow, error)                    { return nil, ErrUnsupported }
func (db *DB) PutDraft(_ DraftRow) error                          { return ErrUnsupported }
func (db *DB) DeleteDraft(_ string) error                         { return ErrUnsupported }
func (db *DB) ReplaceDrafts(_ []DraftRow) error                   { return ErrUnsupported }
func (db *DB) ListAllTurnOverlays() ([]TurnOverlayRow, error)     { return nil, ErrUnsupported }
func (db *DB) PutTurnOverlay(_, _, _ string, _ int64) error       { return ErrUnsupported }
func (db *DB) GetEngineSessionState(_, _ string) (string, int64, bool, error) {
	return "", 0, false, ErrUnsupported
}
func (db *DB) GetEngineSessionStateMeta(_, _ string) (int64, int64, bool, error) {
	return 0, 0, false, ErrUnsupported
}
func (db *DB) PutEngineSessionState(_, _, _ string, _ int64) error { return ErrUnsupported }
func (db *DB) DeleteEngineSessionState(_, _ string) error          { return ErrUnsupported }
func (db *DB) LoadScheduledTasksState() ([]ScheduledTaskRow, string, error) {
	return nil, "", ErrUnsupported
}
func (db *DB) SaveScheduledTasksState(_ []ScheduledTaskRow, _ string, _ int64) error {
	return ErrUnsupported
}
func (db *DB) LoadBotsState() ([]BotRow, string, error)             { return nil, "", ErrUnsupported }
func (db *DB) SaveBotsState(_ []BotRow, _ string, _ int64) error    { return ErrUnsupported }
func (db *DB) AppendRoomRecords(_ RoomRow, _ []RoomRecordRow) error { return ErrUnsupported }
func (db *DB) ListRooms() ([]RoomRow, error)                        { return nil, ErrUnsupported }
func (db *DB) DeleteRoom(string) error                              { return ErrUnsupported }
func (db *DB) LoadRoomRecords(_ string, _ int64, _ int) ([]RoomRecordRow, error) {
	return nil, ErrUnsupported
}
func (db *DB) LoadRoomReads(_ string) (map[string]int64, error) { return nil, ErrUnsupported }
func (db *DB) SaveRoomReads(_ string, _ map[string]int64) error { return ErrUnsupported }
func (db *DB) AppendIssueRecords(_ IssueRow, _ []IssueRecordRow, _ []IssueLinkRow, _ ...PeerNoteRow) error {
	return ErrUnsupported
}
func (db *DB) TakeIssueNumber() (int64, error)              { return 0, ErrUnsupported }
func (db *DB) NextIssueNumber() (int64, error)              { return 0, ErrUnsupported }
func (db *DB) ListIssues() ([]IssueRow, error)              { return nil, ErrUnsupported }
func (db *DB) GetIssue(_ string) (IssueRow, bool, error)    { return IssueRow{}, false, ErrUnsupported }
func (db *DB) IssueOfChange(_ string) (string, bool, error) { return "", false, ErrUnsupported }
func (db *DB) LoadIssueRecords(_ string, _ int64) ([]IssueRecordRow, error) {
	return nil, ErrUnsupported
}
func (db *DB) IssuesWithText(_ string) ([]string, error)        { return nil, ErrUnsupported }
func (db *DB) IssueLinksTo(_, _ string) ([]IssueLinkRow, error) { return nil, ErrUnsupported }
func (db *DB) RemoveIssue(_ string) error                       { return ErrUnsupported }
func (db *DB) AddIssueChanges(_ []IssueChangeRow) error         { return ErrUnsupported }
func (db *DB) AppendFlowRecords(_ FlowRow, _ []FlowRecordRow, _ ...PeerNoteRow) error {
	return ErrUnsupported
}
func (db *DB) ListFlows() ([]FlowRow, error)               { return nil, ErrUnsupported }
func (db *DB) FlowOfChange(_ string) (string, bool, error) { return "", false, ErrUnsupported }
func (db *DB) LoadFlowRecords(_ string, _ int64) ([]FlowRecordRow, error) {
	return nil, ErrUnsupported
}
func (db *DB) RemoveFlow(_ string) error                     { return ErrUnsupported }
func (db *DB) SaveFlowTemplate(_ FlowTemplateRow) error      { return ErrUnsupported }
func (db *DB) ListFlowTemplates() ([]FlowTemplateRow, error) { return nil, ErrUnsupported }
func (db *DB) FlowTemplateVersions(_ string) ([]FlowTemplateRow, error) {
	return nil, ErrUnsupported
}
func (db *DB) DeclineFlowHabit(_ FlowDeclinedRow) error      { return ErrUnsupported }
func (db *DB) ListFlowDeclined() ([]FlowDeclinedRow, error)  { return nil, ErrUnsupported }
func (db *DB) SaveFlowFollowed(_ FlowFollowedRow) error      { return ErrUnsupported }
func (db *DB) ListFlowsFollowed() ([]FlowFollowedRow, error) { return nil, ErrUnsupported }
func (db *DB) ForgetFlowFollowed(_ string) error             { return ErrUnsupported }
func (db *DB) SaveFlowKind(_ FlowKindRow) error              { return ErrUnsupported }
func (db *DB) ListFlowKinds() ([]FlowKindRow, error)         { return nil, ErrUnsupported }
func (db *DB) IssueChanges(_ IssueChangeQuery) ([]IssueChangeRow, error) {
	return nil, ErrUnsupported
}
func (db *DB) IssueChangeRepos() ([]string, error)             { return nil, ErrUnsupported }
func (db *DB) ForgetIssueChanges(_ int64) error                { return ErrUnsupported }
func (db *DB) SetIssueChangesCommit(_ []int64, _ string) error { return ErrUnsupported }
func (db *DB) ReleaseIssueChanges(_, _, _ string) error        { return ErrUnsupported }
func (db *DB) ClaimIssueChanges(_, _ string, _, _ int64, _, _ string, _ []string) error {
	return ErrUnsupported
}
func (db *DB) OldBotMemory() ([]BotMemoryRow, error) { return nil, ErrUnsupported }
func (db *DB) DropOldBotMemory() error               { return ErrUnsupported }

func (db *DB) ListBotRoutines() ([]BotRoutineRow, error)                   { return nil, ErrUnsupported }
func (db *DB) PutBotRoutine(_ BotRoutineRow) error                         { return ErrUnsupported }
func (db *DB) DeleteBotRoutine(_ string) error                             { return ErrUnsupported }
func (db *DB) ListBotSessionMarks() ([]BotSessionMarkRow, error)           { return nil, ErrUnsupported }
func (db *DB) SaveBotSessionMarks(_ []BotSessionMarkRow, _ []string) error { return ErrUnsupported }
func (db *DB) AddBotLog(BotLogRow, int64) error                            { return ErrUnsupported }
func (db *DB) ListBotLog(string, int64, int64) ([]BotLogRow, error)        { return nil, ErrUnsupported }
func (db *DB) DeleteBotLog(string) error                                   { return ErrUnsupported }
func (db *DB) ListBotMemories(string) ([]BotMemoryEntry, error)            { return nil, ErrUnsupported }
func (db *DB) ChangeBotMemories(string, []BotMemoryEntry, []BotMemoryArchive, int64) error {
	return ErrUnsupported
}
func (db *DB) CountBotMemoryUses(string, []string) error    { return ErrUnsupported }
func (db *DB) ForgetBotMemory(string, string) (bool, error) { return false, ErrUnsupported }
func (db *DB) DropBotMemoryArchive(string, int64) error     { return ErrUnsupported }
func (db *DB) DeleteBotMemories(string) error               { return ErrUnsupported }
func (db *DB) AddBotTalk(string, BotTalkRow, int64) error   { return ErrUnsupported }
func (db *DB) ListBotTalk(string, int64, int64, int) ([]BotTalkRow, error) {
	return nil, ErrUnsupported
}
func (db *DB) SaveBotActivity(BotActivityRow, ...string) error { return ErrUnsupported }
func (db *DB) ListBotActivity(int64, int64, string, int) ([]BotActivityRow, error) {
	return nil, ErrUnsupported
}
func (db *DB) GetBotActivity(string) (BotActivityRow, bool, error) {
	return BotActivityRow{}, false, ErrUnsupported
}
func (db *DB) DropBotActivityWords(int64) error                          { return ErrUnsupported }
func (db *DB) DeleteBotActivity(string) error                            { return ErrUnsupported }
func (db *DB) SaveBotActivityReport(string, string, int64) error         { return ErrUnsupported }
func (db *DB) GetBotActivityReport(string) (string, int64, error)        { return "", 0, ErrUnsupported }
func (db *DB) DeleteBotTalk(string) error                                { return ErrUnsupported }
func (db *DB) ListWorktreeLeases() ([]WorktreeLeaseRow, error)           { return nil, ErrUnsupported }
func (db *DB) ReplaceWorktreeLeases(_ []WorktreeLeaseRow) error          { return ErrUnsupported }
func (db *DB) ListLiveActivityDevices() ([]LiveActivityDeviceRow, error) { return nil, ErrUnsupported }
func (db *DB) ReplaceLiveActivityDevices(_ []LiveActivityDeviceRow) error {
	return ErrUnsupported
}
func (db *DB) GetTranslationCache(_ string) (TranslationCacheRow, bool, error) {
	return TranslationCacheRow{}, false, ErrUnsupported
}
func (db *DB) TouchTranslationCache(_ string, _ int64) error { return ErrUnsupported }
func (db *DB) PutTranslationCache(_ TranslationCacheRow, _ int) error {
	return ErrUnsupported
}
func (db *DB) CountTranslationCache() (int64, error) { return 0, ErrUnsupported }
func (db *DB) ClearTranslationCache() (int64, error) { return 0, ErrUnsupported }

func (db *DB) ListLentWorkspaces() ([]LentWorkspaceRow, error)      { return nil, ErrUnsupported }
func (db *DB) PutLentWorkspace(_ LentWorkspaceRow) error            { return ErrUnsupported }
func (db *DB) DeleteLentWorkspace(_ string) error                   { return ErrUnsupported }
func (db *DB) AddPeerNote(_ PeerNoteRow) (int64, error)             { return 0, ErrUnsupported }
func (db *DB) ListPeerNotes(_ string, _ int) ([]PeerNoteRow, error) { return nil, ErrUnsupported }
func (db *DB) PeerNoteDevices() ([]string, error)                   { return nil, ErrUnsupported }
func (db *DB) DeletePeerNotes(_ string, _ int64) error              { return ErrUnsupported }
func (db *DB) PeerNotesApplied(_ string) (int64, error)             { return 0, ErrUnsupported }
func (db *DB) SetPeerNotesApplied(_ string, _ int64) error          { return ErrUnsupported }

func (db *DB) AddBotUsage(BotUsageRow, string) error          { return ErrUnsupported }
func (db *DB) BotUsageSinceMs() (int64, error)                { return 0, ErrUnsupported }
func (db *DB) ListBotUsage(string) ([]BotUsageRow, error)     { return nil, ErrUnsupported }
func (db *DB) DeleteBotRuntime(string) error                  { return ErrUnsupported }
func (db *DB) PutBotConv(BotConvRow) (int64, error)           { return 0, ErrUnsupported }
func (db *DB) ListBotConvs(string, int) ([]BotConvRow, error) { return nil, ErrUnsupported }
func (db *DB) PutBotPlaces([]BotPlaceRow) error               { return ErrUnsupported }
func (db *DB) ListBotPlaces(string) ([]BotPlaceRow, error)    { return nil, ErrUnsupported }
func (db *DB) DeleteBotPlaces(string, string) error           { return ErrUnsupported }
func (db *DB) GetSessionDigest(string) (SessionDigestRow, bool, error) {
	return SessionDigestRow{}, false, ErrUnsupported
}
func (db *DB) PutSessionDigest(SessionDigestRow) (bool, error) { return false, ErrUnsupported }
func (db *DB) DeleteSessionDigest(string) error                { return ErrUnsupported }
func (db *DB) AddUserTraces([]UserTraceRow, int64) error       { return ErrUnsupported }
func (db *DB) ListUserTraces([]string, int64, int) ([]UserTraceRow, error) {
	return nil, ErrUnsupported
}
func (db *DB) ClearUserTraces() error                           { return ErrUnsupported }
func (db *DB) AddUserWords(UserWordsRow, int64, int64) error    { return ErrUnsupported }
func (db *DB) ListUserWords(int64, int) ([]UserWordsRow, error) { return nil, ErrUnsupported }
func (db *DB) ClearUserWords(string) error                      { return ErrUnsupported }
func (db *DB) PutInterests([]InterestRow, []string) error       { return ErrUnsupported }
func (db *DB) ListInterests() ([]InterestRow, error)            { return nil, ErrUnsupported }
func (db *DB) PutOwnWork(OwnWorkRow, []string) error            { return ErrUnsupported }
func (db *DB) ListOwnWork() ([]OwnWorkRow, error)               { return nil, ErrUnsupported }
func (db *DB) PutBotSaying(BotSayingRow, int64) error           { return ErrUnsupported }
func (db *DB) ListBotSayings(string, string, int64, int) ([]BotSayingRow, error) {
	return nil, ErrUnsupported
}
