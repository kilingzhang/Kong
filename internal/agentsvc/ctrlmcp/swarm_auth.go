//go:build !ios && !android

package ctrlmcp

// SwarmMemberInfo supplies live Swarm membership and ownership state for lock-held TargetCheck validation.
type SwarmMemberInfo struct {
	SwarmID         string
	SessionID       string
	MemberName      string
	Role            string // "coordinator" | "worker" | "verifier"
	SpawnedBy       string // member name of creator (e.g. "coordinator" or parent worker)
	ParentSessionID string // session ID of creator
	Killed          bool
}

// SwarmAuthLookup resolves live Swarm membership and ownership facts during lock-held authorization checks.
type SwarmAuthLookup interface {
	LookupMember(swarmID, memberName string) (SwarmMemberInfo, bool)
	LookupSessionMember(sessionID string) (SwarmMemberInfo, bool)
}

// SwarmAuthFuncs adapts plain functions into a SwarmAuthLookup.
type SwarmAuthFuncs struct {
	MemberFn        func(swarmID, memberName string) (SwarmMemberInfo, bool)
	SessionMemberFn func(sessionID string) (SwarmMemberInfo, bool)
}

func (f SwarmAuthFuncs) LookupMember(swarmID, memberName string) (SwarmMemberInfo, bool) {
	if f.MemberFn == nil {
		return SwarmMemberInfo{}, false
	}
	return f.MemberFn(swarmID, memberName)
}

func (f SwarmAuthFuncs) LookupSessionMember(sessionID string) (SwarmMemberInfo, bool) {
	if f.SessionMemberFn == nil {
		return SwarmMemberInfo{}, false
	}
	return f.SessionMemberFn(sessionID)
}
