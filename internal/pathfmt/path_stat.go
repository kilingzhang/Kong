package pathfmt

// PathKind is what a path names on the computer asked about it.
type PathKind uint8

const (
	PathMissing PathKind = iota
	PathFile
	PathDir
)

// PathStat is that answer. Path is the absolute path the computer read the
// name as, when it says.
type PathStat struct {
	Kind PathKind
	Path string
}
