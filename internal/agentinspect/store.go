//go:build !ios && !android

package agentinspect

import (
	"encoding/json"
	"flag"
	"path/filepath"
	"sort"
	"strings"

	"kong/internal/kongdb"
	"kong/internal/redact"
)

type storeDisk struct {
	Version  int            `json:"version"`
	Revision int            `json:"revision"`
	Projects []storeProject `json:"projects"`
	Sessions []storeSession `json:"sessions"`
}

type storeProject struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	RootPath   string            `json:"root_path"`
	CreatedAt  int64             `json:"created_at"`
	UpdatedAt  int64             `json:"updated_at"`
	ArchivedAt *int64            `json:"archived_at,omitempty"`
	Meta       map[string]string `json:"meta,omitempty"`
}

type storeExecutionProfile struct {
	Driver string `json:"driver,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

type storeProviderThread struct {
	Ref      string `json:"ref,omitempty"`
	Driver   string `json:"driver,omitempty"`
	ThreadID string `json:"thread_id,omitempty"`
}

type storeSession struct {
	ID              string                `json:"id"`
	ProjectID       string                `json:"project_id"`
	ThreadID        string                `json:"thread_id,omitempty"`
	Title           string                `json:"title,omitempty"`
	Model           string                `json:"model,omitempty"`
	ReasoningEffort string                `json:"reasoning_effort,omitempty"`
	SandboxMode     string                `json:"sandbox_mode,omitempty"`
	RuntimeMode     string                `json:"runtime_mode,omitempty"`
	Engine          string                `json:"engine,omitempty"`
	UserSelection   storeExecutionProfile `json:"user_selection,omitempty"`
	ProviderThreads []storeProviderThread `json:"provider_threads,omitempty"`
	ActiveThreadRef string                `json:"active_thread_ref,omitempty"`
	Status          string                `json:"status,omitempty"`
	CreatedAt       int64                 `json:"created_at"`
	UpdatedAt       int64                 `json:"updated_at"`
	ArchivedAt      *int64                `json:"archived_at,omitempty"`
}

func normalizeDecodedSession(s *storeSession, rowProvider string) {
	var active storeProviderThread
	if s.ActiveThreadRef != "" {
		for _, pt := range s.ProviderThreads {
			if pt.Ref == s.ActiveThreadRef {
				active = pt
				break
			}
		}
	}
	if active.ThreadID == "" && len(s.ProviderThreads) > 0 {
		active = s.ProviderThreads[len(s.ProviderThreads)-1]
	}
	if strings.TrimSpace(s.ThreadID) == "" {
		s.ThreadID = strings.TrimSpace(active.ThreadID)
	}
	if strings.TrimSpace(s.Model) == "" {
		s.Model = strings.TrimSpace(s.UserSelection.Model)
	}
	if strings.TrimSpace(s.ReasoningEffort) == "" {
		s.ReasoningEffort = strings.TrimSpace(s.UserSelection.Effort)
	}
	if strings.TrimSpace(s.SandboxMode) == "" {
		s.SandboxMode = strings.TrimSpace(s.RuntimeMode)
	}
	if strings.TrimSpace(s.Engine) == "" {
		for _, cand := range []string{s.UserSelection.Driver, active.Driver, rowProvider} {
			if clean := strings.TrimSpace(cand); clean != "" {
				s.Engine = clean
				break
			}
		}
	}
}

func runStore(args []string) error {
	fs := flag.NewFlagSet("inspect store", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	kind := fs.String("kind", "sessions", "sessions, projects, or schema")
	project := fs.String("project", "", "filter sessions by project id")
	status := fs.String("status", "", "filter sessions by status")
	engine := fs.String("engine", "", "filter sessions by runtime engine (codex or antigravity)")
	limit := fs.Int("limit", 50, "maximum rows")
	includeArchived := fs.Bool("include-archived", false, "include archived projects and sessions")
	if err := fs.Parse(args); err != nil {
		return ErrUsage
	}
	cfg, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	dbPath := filepath.Join(cfg.StateDir, kongdb.FileName)
	db, exists, openErr := kongdb.OpenExistingStateDir(cfg.StateDir)
	if openErr != nil || !exists {
		out := map[string]any{
			"v":          1,
			"available":  false,
			"store_file": fileRelative(cfg.StateDir, dbPath),
		}
		if !exists {
			out["reason"] = "kong.db does not exist yet"
		} else {
			out["reason"] = redact.Line(openErr.Error())
		}
		return writeJSON(out)
	}
	defer func() { _ = db.Close() }()

	st, loadErr := db.LoadAgentStore()
	if loadErr != nil {
		return writeJSON(map[string]any{
			"v":          1,
			"available":  false,
			"store_file": fileRelative(cfg.StateDir, dbPath),
			"reason":     redact.Line(loadErr.Error()),
		})
	}
	disk := storeDisk{
		Version:  1,
		Revision: int(st.Meta.Revision),
		Projects: make([]storeProject, 0, len(st.Projects)),
		Sessions: make([]storeSession, 0, len(st.Sessions)),
	}
	for _, pr := range st.Projects {
		var p storeProject
		if json.Unmarshal([]byte(pr.DataJSON), &p) == nil {
			disk.Projects = append(disk.Projects, p)
		}
	}
	for _, sr := range st.Sessions {
		var s storeSession
		if json.Unmarshal([]byte(sr.DataJSON), &s) == nil {
			normalizeDecodedSession(&s, sr.Provider)
			disk.Sessions = append(disk.Sessions, s)
		}
	}

	max := clampLimit(*limit)
	switch strings.ToLower(strings.TrimSpace(*kind)) {
	case "schema":
		byEngine := make(map[string]int)
		for _, sess := range disk.Sessions {
			eng := strings.ToLower(strings.TrimSpace(sess.Engine))
			if eng == "" {
				eng = "codex"
			}
			byEngine[eng]++
		}
		counts := map[string]int{
			"projects":             len(disk.Projects),
			"sessions":             len(disk.Sessions),
			"codex_sessions":       byEngine["codex"],
			"antigravity_sessions": byEngine["antigravity"],
			"claude_sessions":      byEngine["claude"],
		}
		for eng, n := range byEngine {
			counts[eng+"_sessions"] = n
		}
		return writeJSON(map[string]any{
			"v":              2,
			"engine":         "sqlite",
			"store":          kongdb.FileName,
			"revision":       disk.Revision,
			"counts":         counts,
			"project_fields": []string{"id", "name", "root_path", "created_at", "updated_at", "archived_at", "meta"},
			"session_fields": []string{"id", "project_id", "thread_id", "title", "model", "reasoning_effort", "sandbox_mode", "engine", "status", "created_at", "updated_at", "archived_at"},
			"note":           "Read-only SQLite metadata. Message bodies are not stored here and are never returned.",
		})
	case "projects":
		return writeProjectRows(&disk, max, *includeArchived)
	case "sessions", "":
		return writeSessionRows(&disk, max, *project, *status, *engine, *includeArchived)
	default:
		return ErrUsage
	}
}

func writeProjectRows(disk *storeDisk, limit int, includeArchived bool) error {
	projects := make([]storeProject, 0, len(disk.Projects))
	for _, project := range disk.Projects {
		if project.ArchivedAt != nil && !includeArchived {
			continue
		}
		projects = append(projects, project)
	}
	sort.SliceStable(projects, func(i, j int) bool { return projects[i].UpdatedAt > projects[j].UpdatedAt })
	total := len(projects)
	if len(projects) > limit {
		projects = projects[:limit]
	}
	rows := make([]map[string]any, 0, len(projects))
	for _, project := range projects {
		row := map[string]any{
			"id":         project.ID,
			"name":       redact.Line(project.Name),
			"root_path":  redact.Line(project.RootPath),
			"created_at": project.CreatedAt,
			"updated_at": project.UpdatedAt,
			"archived":   project.ArchivedAt != nil,
			"creation":   project.Meta["system"] == "creation",
		}
		if project.Meta != nil {
			meta := make(map[string]string, len(project.Meta))
			for key, value := range project.Meta {
				meta[key] = redact.Line(value)
			}
			row["meta"] = meta
		}
		rows = append(rows, row)
	}
	return writeJSON(map[string]any{
		"v":        1,
		"kind":     "projects",
		"total":    total,
		"returned": len(rows),
		"limit":    limit,
		"projects": rows,
	})
}

func writeSessionRows(disk *storeDisk, limit int, projectFilter, statusFilter, engineFilter string, includeArchived bool) error {
	projectFilter = strings.TrimSpace(projectFilter)
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	engineFilter = strings.ToLower(strings.TrimSpace(engineFilter))
	sessions := make([]storeSession, 0, len(disk.Sessions))
	for _, session := range disk.Sessions {
		if session.ArchivedAt != nil && !includeArchived {
			continue
		}
		if projectFilter != "" && session.ProjectID != projectFilter {
			continue
		}
		if statusFilter != "" && strings.ToLower(session.Status) != statusFilter {
			continue
		}
		sessEngine := strings.ToLower(strings.TrimSpace(session.Engine))
		if sessEngine == "" {
			sessEngine = "codex"
		}
		if engineFilter != "" && sessEngine != engineFilter {
			continue
		}
		sessions = append(sessions, session)
	}
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].UpdatedAt > sessions[j].UpdatedAt })
	total := len(sessions)
	if len(sessions) > limit {
		sessions = sessions[:limit]
	}
	rows := make([]map[string]any, 0, len(sessions))
	for _, session := range sessions {
		rows = append(rows, map[string]any{
			"id":               session.ID,
			"project_id":       session.ProjectID,
			"thread_id":        session.ThreadID,
			"title":            redact.Line(session.Title),
			"model":            session.Model,
			"reasoning_effort": session.ReasoningEffort,
			"sandbox_mode":     session.SandboxMode,
			"engine":           session.Engine,
			"status":           session.Status,
			"created_at":       session.CreatedAt,
			"updated_at":       session.UpdatedAt,
			"archived":         session.ArchivedAt != nil,
		})
	}
	return writeJSON(map[string]any{
		"v":        1,
		"kind":     "sessions",
		"total":    total,
		"returned": len(rows),
		"limit":    limit,
		"sessions": rows,
		"note":     "Metadata only. Message bodies and tool output are not returned by this command.",
	})
}
