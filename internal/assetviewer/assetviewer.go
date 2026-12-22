// Package assetviewer holds the offline web viewer for files that are not
// plain text (3D models, pictures, fonts, archives, documents, data, MIDI and
// any other binary file) and says which viewer opens a file. The sources are
// in src; web is built from them by script/build-asset-viewer.sh.
package assetviewer

import (
	"embed"
	"io/fs"
	"path"
	"strings"
)

// Kind is the viewer a file opens in.
type Kind string

const (
	None     Kind = ""
	Model    Kind = "model"
	Texture  Kind = "texture"
	Font     Kind = "font"
	Blend    Kind = "blend"
	CAD      Kind = "cad"
	Archive  Kind = "archive"
	Document Kind = "document"
	Sheet    Kind = "sheet"
	Data     Kind = "data"
	MIDI     Kind = "midi"
	// Hex shows the bytes of a binary file no other viewer opens.
	Hex Kind = "hex"
)

type format struct {
	kind Kind
	// text marks formats that can also be read as source.
	text bool
}

var formats = map[string]format{
	".glb": {kind: Model}, ".gltf": {kind: Model, text: true}, ".vrm": {kind: Model},
	".obj": {kind: Model, text: true}, ".fbx": {kind: Model, text: true},
	".stl": {kind: Model, text: true}, ".ply": {kind: Model, text: true},
	".dae": {kind: Model, text: true}, ".3ds": {kind: Model}, ".3mf": {kind: Model},
	".amf": {kind: Model, text: true}, ".usd": {kind: Model}, ".usda": {kind: Model, text: true},
	".usdc": {kind: Model}, ".usdz": {kind: Model}, ".wrl": {kind: Model, text: true},
	".vrml": {kind: Model, text: true}, ".vox": {kind: Model}, ".pcd": {kind: Model, text: true},
	".xyz": {kind: Model, text: true}, ".lwo": {kind: Model}, ".md2": {kind: Model},
	".bvh": {kind: Model, text: true}, ".kmz": {kind: Model}, ".drc": {kind: Model},
	".vtk": {kind: Model, text: true}, ".vtp": {kind: Model, text: true},

	".tga": {kind: Texture}, ".dds": {kind: Texture}, ".ktx": {kind: Texture},
	".ktx2": {kind: Texture}, ".hdr": {kind: Texture}, ".exr": {kind: Texture},
	".psd": {kind: Texture}, ".psb": {kind: Texture}, ".qoi": {kind: Texture},

	".ttf": {kind: Font}, ".otf": {kind: Font}, ".woff": {kind: Font}, ".woff2": {kind: Font},

	".blend": {kind: Blend}, ".blend1": {kind: Blend},

	".ico":  {kind: Texture},
	".cur":  {kind: Texture},
	".icns": {kind: Texture},
	".avif": {kind: Texture},
	".heic": {kind: Texture},
	".heif": {kind: Texture},
	".pbm":  {kind: Texture},
	".pgm":  {kind: Texture},
	".ppm":  {kind: Texture},
	".pnm":  {kind: Texture},
	".pcx":  {kind: Texture},

	".step": {kind: CAD, text: true},
	".stp":  {kind: CAD, text: true},
	".iges": {kind: CAD, text: true},
	".igs":  {kind: CAD, text: true},
	".brep": {kind: CAD, text: true},
	".dxf":  {kind: CAD, text: true},

	".zip":          {kind: Archive},
	".jar":          {kind: Archive},
	".apk":          {kind: Archive},
	".ipa":          {kind: Archive},
	".aar":          {kind: Archive},
	".aab":          {kind: Archive},
	".xpi":          {kind: Archive},
	".vsix":         {kind: Archive},
	".nupkg":        {kind: Archive},
	".whl":          {kind: Archive},
	".tar":          {kind: Archive},
	".tgz":          {kind: Archive},
	".gz":           {kind: Archive},
	".bz2":          {kind: Archive},
	".tbz":          {kind: Archive},
	".tbz2":         {kind: Archive},
	".xz":           {kind: Archive},
	".txz":          {kind: Archive},
	".7z":           {kind: Archive},
	".rar":          {kind: Archive},
	".cab":          {kind: Archive},
	".iso":          {kind: Archive},
	".unitypackage": {kind: Archive},
	".pk3":          {kind: Archive},
	".pk4":          {kind: Archive},
	".love":         {kind: Archive},
	".msix":         {kind: Archive},
	".appx":         {kind: Archive},
	".war":          {kind: Archive},
	".ear":          {kind: Archive},

	".docx":  {kind: Document},
	".docm":  {kind: Document},
	".dotx":  {kind: Document},
	".pptx":  {kind: Document},
	".pptm":  {kind: Document},
	".ppsx":  {kind: Document},
	".odt":   {kind: Document},
	".ott":   {kind: Document},
	".odp":   {kind: Document},
	".epub":  {kind: Document},
	".pages": {kind: Document},
	".key":   {kind: Document},
	".rtf":   {kind: Document, text: true},

	".xlsx":    {kind: Sheet},
	".xlsm":    {kind: Sheet},
	".xlsb":    {kind: Sheet},
	".xls":     {kind: Sheet},
	".xltx":    {kind: Sheet},
	".ods":     {kind: Sheet},
	".numbers": {kind: Sheet},

	".parquet":     {kind: Data},
	".npy":         {kind: Data},
	".npz":         {kind: Data},
	".safetensors": {kind: Data},
	".gguf":        {kind: Data},

	".mid":  {kind: MIDI},
	".midi": {kind: MIDI},
	".kar":  {kind: MIDI},
}

func lookup(filePath string) format {
	return formats[strings.ToLower(path.Ext(strings.ReplaceAll(filePath, "\\", "/")))]
}

// KindOf is the viewer for filePath, None when it has none.
func KindOf(filePath string) Kind { return lookup(filePath).kind }

// HasSource reports whether filePath may also be shown as text.
func HasSource(filePath string) bool { return lookup(filePath).text }

//go:embed web
var web embed.FS

// Files is the viewer page and everything it loads.
func Files() fs.FS {
	sub, err := fs.Sub(web, "web")
	if err != nil {
		panic(err) // web is embedded above
	}
	return sub
}
