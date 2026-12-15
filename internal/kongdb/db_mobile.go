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
func (db *DB) UpsertNodeIdentity(_ NodeIdentity) error        { return ErrUnsupported }
func (db *DB) UpdateICloudBinding(_, _ string, _ int64) error { return ErrUnsupported }
func (db *DB) ListPeerNodes() ([]PeerNodeRow, error)          { return nil, ErrUnsupported }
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
func (db *DB) SetPeerNodeAuthFailure(_ string, _ bool, _ string, _ int64) error {
	return ErrUnsupported
}
func (db *DB) ListPairedDevices() ([]PairedDeviceRow, error)     { return nil, ErrUnsupported }
func (db *DB) UpsertPairedDevice(_ PairedDeviceRow) error        { return ErrUnsupported }
func (db *DB) ReplacePairedDevices(_ []PairedDeviceRow) error    { return ErrUnsupported }
func (db *DB) DeletePairedDevice(_ string) (bool, error)         { return false, ErrUnsupported }
func (db *DB) DeletePairedDevicesByKind(_ string) (int64, error) { return 0, ErrUnsupported }
func (db *DB) LoadAgentStore() (AgentStoreState, error)          { return AgentStoreState{}, ErrUnsupported }
func (db *DB) SaveAgentStore(_ AgentStoreState) error            { return ErrUnsupported }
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
func (db *DB) LoadBotsState() ([]BotRow, string, error)               { return nil, "", ErrUnsupported }
func (db *DB) SaveBotsState(_ []BotRow, _ string, _ int64) error      { return ErrUnsupported }
func (db *DB) ListBotMemory(_ string, _ bool) ([]BotMemoryRow, error) { return nil, ErrUnsupported }
func (db *DB) InsertBotMemory(_ BotMemoryRow) error                   { return ErrUnsupported }
func (db *DB) UpdateBotMemoryText(_, _ string, _ int64) (bool, error) { return false, ErrUnsupported }
func (db *DB) DeleteBotMemory(_ string) (bool, error)                 { return false, ErrUnsupported }
func (db *DB) DeleteBotMemoryOfBot(_ string) error                    { return ErrUnsupported }
func (db *DB) PruneBotMemoryKind(_, _ string, _ int) error            { return ErrUnsupported }

func (db *DB) ListBotRoutines() ([]BotRoutineRow, error)                   { return nil, ErrUnsupported }
func (db *DB) PutBotRoutine(_ BotRoutineRow) error                         { return ErrUnsupported }
func (db *DB) DeleteBotRoutine(_ string) error                             { return ErrUnsupported }
func (db *DB) ListBotSessionMarks() ([]BotSessionMarkRow, error)           { return nil, ErrUnsupported }
func (db *DB) SaveBotSessionMarks(_ []BotSessionMarkRow, _ []string) error { return ErrUnsupported }
func (db *DB) ListWorktreeLeases() ([]WorktreeLeaseRow, error)             { return nil, ErrUnsupported }
func (db *DB) ReplaceWorktreeLeases(_ []WorktreeLeaseRow) error            { return ErrUnsupported }
func (db *DB) ListLiveActivityDevices() ([]LiveActivityDeviceRow, error)   { return nil, ErrUnsupported }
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
