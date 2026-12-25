package kit

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"kong/internal/pathfmt"
)

func ExpandHomePath(p string) string {
	if isHomePath(p) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			rel := filepath.FromSlash(strings.ReplaceAll(p[2:], "\\", "/"))
			return filepath.Join(home, rel)
		}
	}
	return p
}

// isHomePath reports whether p is written from a home folder.
func isHomePath(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsDriveAbs(p string) bool {
	return len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func isWindowsDriveRoot(p string) bool {
	return len(p) == 2 && isASCIIAlpha(p[0]) && p[1] == ':'
}

func isWindowsUNCAbs(p string) bool {
	return strings.HasPrefix(p, `\\`)
}

func isWindowsStylePath(p string) bool {
	if isWindowsDriveAbs(p) || isWindowsDriveRoot(p) || isWindowsUNCAbs(p) {
		return true
	}
	return p != "" && !strings.HasPrefix(p, "/") && strings.ContainsRune(p, '\\')
}

// IsAnyOSAbsPath reports whether p is an absolute path on POSIX or Windows
// (including drive-letter and UNC paths), independent of client GOOS.
func IsAnyOSAbsPath(p string) bool {
	return isAnyOSAbsPath(strings.TrimSpace(p))
}

func isAnyOSAbsPath(p string) bool {
	return isWindowsDriveAbs(p) || isWindowsUNCAbs(p) || strings.HasPrefix(p, "/") || filepath.IsAbs(p)
}

// PathWithinBase reports whether target lies within or equals baseDir across
// POSIX and Windows host path conventions.
func PathWithinBase(baseDir, target string) bool {
	if strings.TrimSpace(baseDir) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	cleanTarget := CleanRemoteOrLocalPath(target)
	if !isAnyOSAbsPath(cleanTarget) {
		cleanTarget = JoinRemoteOrLocalPath(baseDir, target)
	}
	_, ok := relPathWithinBase(baseDir, cleanTarget)
	return ok
}

// PathInFolder reports whether path, which is absolute or from the home
// folder, names something in folder.
func PathInFolder(folder, path string) bool {
	return !strings.HasPrefix(strings.TrimSpace(path), "~") && PathWithinBase(folder, path)
}

func cleanWindowsPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		slash := strings.TrimPrefix(strings.ReplaceAll(trimmed, "\\", "/"), "//")
		server, afterServer, hasShare := strings.Cut(slash, "/")
		share, sub, hasSub := strings.Cut(afterServer, "/")
		if server != "" && share != "" {
			root := `\\` + server + `\` + share
			if !hasSub || strings.Trim(sub, "/") == "" {
				return root
			}
			cleaned := path.Clean("/" + sub)
			if cleaned == "/" {
				return root
			}
			return root + strings.ReplaceAll(cleaned, "/", `\`)
		}
		if hasShare && server != "" {
			return `\\` + server + `\` + strings.ReplaceAll(afterServer, "/", `\`)
		}
		return `\\` + strings.Trim(strings.ReplaceAll(trimmed, "/", `\`), `\`)
	}
	if isWindowsDriveAbs(trimmed) {
		drive := trimmed[:2]
		cleaned := path.Clean("/" + strings.ReplaceAll(trimmed[2:], "\\", "/"))
		return drive + strings.ReplaceAll(cleaned, "/", `\`)
	}
	cleaned := path.Clean(strings.ReplaceAll(trimmed, "\\", "/"))
	return strings.ReplaceAll(cleaned, "/", `\`)
}

// CleanRemoteOrLocalPath cleans p using Windows rules for Windows drive/UNC
// paths and POSIX/native rules otherwise, independent of client GOOS.
func CleanRemoteOrLocalPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if isWindowsDriveAbs(p) || isWindowsUNCAbs(p) {
		return cleanWindowsPath(p)
	}
	if strings.HasPrefix(p, "/") {
		if filepath.Separator == '/' {
			return filepath.Clean(p)
		}
		return path.Clean(strings.ReplaceAll(p, "\\", "/"))
	}
	if strings.ContainsRune(p, '\\') {
		return cleanWindowsPath(p)
	}
	return filepath.Clean(p)
}

// RemotePathDir returns the parent directory of raw across POSIX and Windows
// paths so remote Windows paths split cleanly on macOS and iOS clients.
func RemotePathDir(raw string) string {
	p := CleanRemoteOrLocalPath(raw)
	if p == "" {
		return ""
	}
	if isWindowsDriveAbs(p) {
		d := path.Dir(strings.ReplaceAll(p[2:], "\\", "/"))
		if d == "." || d == "/" || d == "" {
			return p[:2] + `\`
		}
		return p[:2] + strings.ReplaceAll(d, "/", `\`)
	}
	if isWindowsUNCAbs(p) {
		parts := strings.Split(strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "//"), "/")
		if len(parts) <= 2 {
			return `\\` + strings.Join(parts, `\`)
		}
		return `\\` + strings.Join(parts[:len(parts)-1], `\`)
	}
	if strings.HasPrefix(p, "/") {
		d := path.Dir(p)
		if d == "." {
			return "/"
		}
		return d
	}
	if strings.ContainsRune(p, '\\') {
		d := path.Dir(strings.ReplaceAll(p, "\\", "/"))
		if d == "." {
			return "."
		}
		return strings.ReplaceAll(d, "/", `\`)
	}
	return filepath.Dir(p)
}

// RemotePathExt returns the extension of raw's final path component across
// POSIX and Windows paths.
func RemotePathExt(raw string) string {
	base := RemotePathBase(raw)
	if base == "" || isWindowsDriveRoot(base) {
		return ""
	}
	if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
		return base[dot:]
	}
	return ""
}

func windowsRelIfInside(cleanRoot, cleanTarget string) (string, bool) {
	slashRoot := strings.TrimRight(strings.ReplaceAll(cleanRoot, "\\", "/"), "/")
	slashTarget := strings.TrimRight(strings.ReplaceAll(cleanTarget, "\\", "/"), "/")
	if slashRoot == "" || slashTarget == "" {
		return "", false
	}
	if strings.EqualFold(slashTarget, slashRoot) {
		return ".", true
	}
	prefix := slashRoot + "/"
	if len(slashTarget) > len(prefix) && strings.EqualFold(slashTarget[:len(prefix)], prefix) {
		return strings.TrimPrefix(slashTarget[len(prefix):], "/"), true
	}
	return "", false
}

func posixRelIfInside(cleanRoot, cleanTarget string) (string, bool) {
	if cleanRoot == "" || cleanTarget == "" {
		return "", false
	}
	if cleanRoot == "/" {
		if cleanTarget == "/" {
			return ".", true
		}
		if strings.HasPrefix(cleanTarget, "/") {
			return strings.TrimPrefix(cleanTarget, "/"), true
		}
		return "", false
	}
	if cleanTarget == cleanRoot {
		return ".", true
	}
	prefix := strings.TrimRight(cleanRoot, "/") + "/"
	if strings.HasPrefix(cleanTarget, prefix) {
		return strings.TrimPrefix(cleanTarget[len(prefix):], "/"), true
	}
	return "", false
}

// sharedMountRoot matches the folder a computer mounts another computer's
// project in to run a turn on it: <state dir>/ws/<attachment>/<project>. Such
// a path is translated before it is stored; this reads the ones in text still
// streaming and in chats stored before that.
var sharedMountRoot = regexp.MustCompile(`[\\/]ws[\\/]att-[0-9a-f]{16}[\\/][^\\/]+`)

// JoinRemoteOrLocalPath joins rawPath onto baseDir (unless rawPath is already
// absolute on either Windows or POSIX), preserving the host path convention.
//
// An agent working on a mounted project names its files by the mount, which
// the project's computer does not have, so such a path is read inside baseDir.
func JoinRemoteOrLocalPath(baseDir, rawPath string) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return ""
	}
	base := strings.TrimSpace(baseDir)
	if isAnyOSAbsPath(p) {
		mount := sharedMountRoot.FindStringIndex(p)
		if mount == nil || base == "" {
			return CleanRemoteOrLocalPath(p)
		}
		p = strings.TrimLeft(strings.ReplaceAll(p[mount[1]:], `\`, "/"), "/")
		if p == "" {
			return CleanRemoteOrLocalPath(base)
		}
	}
	if base == "" {
		return ""
	}
	if isWindowsDriveAbs(base) || isWindowsUNCAbs(base) {
		cleanBase := cleanWindowsPath(base)
		return cleanWindowsPath(strings.TrimRight(cleanBase, `\`) + `\` + strings.ReplaceAll(p, "/", `\`))
	}
	if strings.HasPrefix(base, "/") && filepath.Separator != '/' {
		cleanBase := path.Clean(strings.ReplaceAll(base, "\\", "/"))
		return path.Clean(strings.TrimRight(cleanBase, "/") + "/" + strings.ReplaceAll(p, "\\", "/"))
	}
	return filepath.Clean(filepath.Join(filepath.Clean(base), filepath.FromSlash(p)))
}

func relIfInside(root, target string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "" || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func RelPath(projectRoot, target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	cleanTarget := CleanRemoteOrLocalPath(target)
	if projectRoot != "" && isAnyOSAbsPath(cleanTarget) {
		cleanRoot := CleanRemoteOrLocalPath(projectRoot)
		if isWindowsStylePath(cleanRoot) || isWindowsStylePath(cleanTarget) {
			if isWindowsStylePath(cleanRoot) && isWindowsStylePath(cleanTarget) {
				if rel, ok := windowsRelIfInside(cleanRoot, cleanTarget); ok {
					return rel
				}
			}
			return strings.ReplaceAll(pathfmt.ShortenHome(cleanTarget), "\\", "/")
		}
		if strings.HasPrefix(cleanRoot, "/") && strings.HasPrefix(cleanTarget, "/") {
			if rel, ok := posixRelIfInside(cleanRoot, cleanTarget); ok {
				return rel
			}
		}
		if rel, ok := relIfInside(cleanRoot, cleanTarget); ok {
			return rel
		}
		normPrivate := func(p string) string {
			if strings.HasPrefix(p, "/private/") {
				return strings.TrimPrefix(p, "/private")
			}
			return p
		}
		if rel, ok := relIfInside(normPrivate(cleanRoot), normPrivate(cleanTarget)); ok {
			return rel
		}
		if rr, err := filepath.EvalSymlinks(cleanRoot); err == nil {
			if rt, err := filepath.EvalSymlinks(cleanTarget); err == nil {
				if rel, ok := relIfInside(filepath.Clean(rr), filepath.Clean(rt)); ok {
					return rel
				}
			} else if rdir, err := filepath.EvalSymlinks(filepath.Dir(cleanTarget)); err == nil {
				joined := filepath.Join(rdir, filepath.Base(cleanTarget))
				if rel, ok := relIfInside(filepath.Clean(rr), filepath.Clean(joined)); ok {
					return rel
				}
			}
		}
	}
	return strings.ReplaceAll(pathfmt.ShortenHome(cleanTarget), "\\", "/")
}

func relPathWithinBase(baseDir, targetPath string) (string, bool) {
	if baseDir == "" || targetPath == "" {
		return "", false
	}
	cleanBase := CleanRemoteOrLocalPath(baseDir)
	cleanTarget := CleanRemoteOrLocalPath(targetPath)
	if isWindowsStylePath(cleanBase) || isWindowsStylePath(cleanTarget) {
		if isWindowsStylePath(cleanBase) && isWindowsStylePath(cleanTarget) {
			if rel, ok := windowsRelIfInside(cleanBase, cleanTarget); ok && rel != "." {
				return rel, true
			}
		}
		return "", false
	}
	if strings.HasPrefix(cleanBase, "/") && strings.HasPrefix(cleanTarget, "/") {
		if rel, ok := posixRelIfInside(cleanBase, cleanTarget); ok && rel != "." {
			return rel, true
		}
	}
	relWithin := func(root, target string) (string, bool) {
		rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	if rel, ok := relWithin(cleanBase, cleanTarget); ok {
		return rel, true
	}
	resolvedBase, errBase := filepath.EvalSymlinks(cleanBase)
	resolvedTarget, errTarget := filepath.EvalSymlinks(cleanTarget)
	if errBase == nil && errTarget == nil {
		return relWithin(resolvedBase, resolvedTarget)
	}
	return "", false
}

func FilePreviewCrumbSegments(p, projectRoot string) (labels, dirs []string) {
	cleanPath := CleanRemoteOrLocalPath(p)
	if cleanPath == "" {
		return nil, nil
	}
	dirAbs := RemotePathDir(cleanPath)
	if rel, ok := relPathWithinBase(projectRoot, cleanPath); ok {
		relDir := path.Dir(rel)
		if relDir == "." || relDir == "/" || relDir == "" {
			return nil, nil
		}
		var parts []string
		for _, part := range strings.Split(relDir, "/") {
			if part != "" {
				parts = append(parts, part)
			}
		}
		if len(parts) == 0 {
			return nil, nil
		}
		dirs = make([]string, len(parts))
		cur := dirAbs
		for i := len(parts) - 1; i >= 0; i-- {
			dirs[i] = cur
			cur = RemotePathDir(cur)
		}
		return parts, dirs
	}
	if isWindowsDriveAbs(dirAbs) {
		driveRoot := dirAbs[:2] + `\`
		labels = append(labels, dirAbs[:2])
		dirs = append(dirs, driveRoot)
		cur := driveRoot
		rest := strings.Trim(strings.ReplaceAll(dirAbs[2:], "\\", "/"), "/")
		if rest != "" {
			for _, part := range strings.Split(rest, "/") {
				if part == "" {
					continue
				}
				cur = strings.TrimRight(cur, `\`) + `\` + part
				labels = append(labels, part)
				dirs = append(dirs, cur)
			}
		}
		return labels, dirs
	}
	if isWindowsUNCAbs(dirAbs) {
		parts := strings.Split(strings.TrimPrefix(strings.ReplaceAll(dirAbs, "\\", "/"), "//"), "/")
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			cur := `\\` + parts[0] + `\` + parts[1]
			labels = append(labels, cur)
			dirs = append(dirs, cur)
			for _, part := range parts[2:] {
				if part == "" {
					continue
				}
				cur += `\` + part
				labels = append(labels, part)
				dirs = append(dirs, cur)
			}
			return labels, dirs
		}
	}
	display := filepath.ToSlash(pathfmt.ShortenHome(dirAbs))
	if display == "" || display == "." || display == "/" {
		return nil, nil
	}
	rooted := strings.HasPrefix(display, "/")
	cur := ""
	for _, part := range strings.Split(strings.Trim(display, "/"), "/") {
		if part == "" {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		abs := cur
		if rooted {
			abs = "/" + cur
		}
		labels = append(labels, part)
		dirs = append(dirs, filepath.FromSlash(ExpandHomePath(abs)))
	}
	return labels, dirs
}

func SplitDisplayPath(absPath, projectRoot string) (dirPart, basePart string) {
	if absPath == "" {
		return "", ""
	}
	cleanAbs := CleanRemoteOrLocalPath(absPath)
	basePart = RemotePathBase(cleanAbs)
	display := cleanAbs
	if rel, ok := relPathWithinBase(projectRoot, cleanAbs); ok {
		display = rel
	} else {
		display = pathfmt.ShortenHome(cleanAbs)
	}
	dir := strings.ReplaceAll(RemotePathDir(display), "\\", "/")
	if dir == "." || dir == "/" {
		dir = ""
	}
	return dir, basePart
}
