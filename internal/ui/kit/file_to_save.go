package kit

// FileToSave is a file that the user can save to the device in hand.
type FileToSave struct {
	// Name is what the copy is called, "" for the name in Path.
	Name string
	// ServerID is the computer that has the file at Path.
	ServerID, Path string
	// OnDevice says that Path is on the device in hand, whatever ServerID is.
	OnDevice bool
	// Read returns the content of a file that has no path.
	Read func() ([]byte, error)
}

// Known reports whether there is anything to save.
func (f FileToSave) Known() bool { return f.Path != "" || f.Read != nil }

// FileName is what the copy is called.
func (f FileToSave) FileName() string {
	if f.Name != "" {
		return f.Name
	}
	return RemotePathBase(f.Path)
}
