package kongd

type FSListInput struct {
	Path          string `json:"path,omitempty"`
	IncludeHidden bool   `json:"include_hidden,omitempty"`
	DirsOnly      bool   `json:"dirs_only,omitempty"`
}

type FSEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir"`
	IsSymlink bool   `json:"is_symlink,omitempty"`
	Size      int64  `json:"size"`
	ModTime   string `json:"mod_time,omitempty"`
}

type FSListOutput struct {
	Path      string    `json:"path"`
	Parent    string    `json:"parent,omitempty"`
	HomeDir   string    `json:"home_dir,omitempty"`
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated,omitempty"`
}

type FSMkdirInput struct {
	Path string `json:"path"`
}

type FSStatInput struct {
	Path string `json:"path"`
}

type FSStatOutput struct {
	Path          string `json:"path"`
	RealPath      string `json:"real_path,omitempty"`
	Name          string `json:"name"`
	Exists        bool   `json:"exists"`
	IsDir         bool   `json:"is_dir"`
	IsSymlink     bool   `json:"is_symlink,omitempty"`
	BrokenSymlink bool   `json:"broken_symlink,omitempty"`
	Size          int64  `json:"size"`
	Mode          string `json:"mode,omitempty"`
	ModTime       string `json:"mod_time,omitempty"`
	Kind          string `json:"kind"` // "directory", "text", "image", "sqlite", "pdf", "binary", "missing"
	Mime          string `json:"mime,omitempty"`
}

type FSReadInput struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type FSReadOutput struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Offset    int64  `json:"offset"`
	BytesRead int    `json:"bytes_read"`
	EOF       bool   `json:"eof"`
	Truncated bool   `json:"truncated"`
	Encoding  string `json:"encoding"` // "utf8" or "base64"
	Content   string `json:"content"`
	Kind      string `json:"kind"`
	Mime      string `json:"mime,omitempty"`
}

type FSGitInfoInput struct {
	Path string `json:"path"`
}

type FSGitInfoOutput struct {
	IsRepo bool              `json:"is_repo"`
	Root   string            `json:"root,omitempty"`
	Branch string            `json:"branch,omitempty"`
	Files  map[string]string `json:"files,omitempty"`
}

type FSGitDiffInput struct {
	Path   string `json:"path"`
	File   string `json:"file,omitempty"`
	Staged bool   `json:"staged,omitempty"`
}

type FSGitDiffOutput struct {
	IsRepo    bool   `json:"is_repo"`
	Root      string `json:"root,omitempty"`
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated,omitempty"`
}

type FSUploadAttachmentInput struct {
	UploadID string `json:"upload_id,omitempty"`
	Filename string `json:"filename"`
	Mime     string `json:"mime,omitempty"`
	DataB64  string `json:"data_base64"`
	Offset   int64  `json:"offset,omitempty"`
	EOF      bool   `json:"eof"`
}

type FSUploadAttachmentOutput struct {
	UploadID  string `json:"upload_id"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Completed bool   `json:"completed"`
}

const (
	maxUploadChunkBytes = 512 << 10 // 512 KiB decoded per chunk
	maxUploadTotalBytes = 32 << 20  // 32 MiB per attachment
)
