// Package workshopslot owns Creation Mode build slots, canary checks, and promotion.
// Active spec: docs/specs/creation-and-observability.md
package workshopslot

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/kongproto"
)

const (
	machoCodeSigCmd = macho.LoadCmd(0x1d) // LC_CODE_SIGNATURE
	csMagicEmbedded = 0xfade0cc0
	csMagicCodeDir  = 0xfade0c02
	csSlotCodeDir   = 0
)

// RootDir returns the Creation Mode state root.
func RootDir(stateDir string) string {
	return filepath.Join(filepath.Clean(stateDir), kongproto.RootDirName)
}

func ActivePath(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "active.json")
}

func BootSentinelPath(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "boot_sentinel.json")
}

func UISnapshotPath(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "ui_snapshot.json")
}

func ToolchainDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "toolchain")
}

func ObjectsDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "objects")
}

func BaselinesDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "baselines")
}

func BaselinePath(stateDir, version string) string {
	return filepath.Join(BaselinesDir(stateDir), SanitizeComponent(version)+".json")
}

func FeaturesDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "features")
}

func FeaturesIndexPath(stateDir string) string {
	return filepath.Join(FeaturesDir(stateDir), "index.json")
}

func FeaturePath(stateDir, id string) string {
	return filepath.Join(FeaturesDir(stateDir), SanitizeComponent(id)+".json")
}

func RepoDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "repo")
}

func BuildsDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "builds")
}

func SlotDir(stateDir, slot string) string {
	return filepath.Join(BuildsDir(stateDir), SanitizeComponent(slot))
}

func ExportsDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "exports")
}

func VersionsDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "versions")
}

func VersionsIndexPath(stateDir string) string {
	return filepath.Join(VersionsDir(stateDir), "index.json")
}

func VersionDir(stateDir, id string) string {
	return filepath.Join(VersionsDir(stateDir), SanitizeComponent(id))
}

func VersionMetaPath(stateDir, id string) string {
	return filepath.Join(VersionDir(stateDir, id), "version.json")
}

func SlotSourceDeltasPath(stateDir, slot string) string {
	return filepath.Join(SlotDir(stateDir, slot), "source_deltas.json")
}

func InactiveSlot(active string) string {
	if active == kongproto.SlotA {
		return kongproto.SlotB
	}
	return kongproto.SlotA
}

func IsValidTargetSlot(slot string) bool {
	return slot == kongproto.SlotFactory || slot == kongproto.SlotA || slot == kongproto.SlotB
}

func SanitizeComponent(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "default"
	}
	return out
}

// ComputeManifestCanonical returns the exact canonical payload verified by cmd/kong-host.
func ComputeManifestCanonical(m kongproto.Manifest) string {
	return fmt.Sprintf("%d\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s",
		m.V, m.Slot, m.BuildID, m.BaseVersion, m.SrcSHA256,
		m.DylibSHA256, m.DylibCDHash, m.ServerSHA, m.BundleID, m.TeamID)
}

// SignManifest computes the HMAC-SHA256 tag over canonical manifest fields.
func SignManifest(key []byte, m *kongproto.Manifest) error {
	if len(key) != 32 {
		return fmt.Errorf("invalid host key length %d", len(key))
	}
	m.V = 1
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(ComputeManifestCanonical(*m)))
	m.HMACSHA256 = hex.EncodeToString(mac.Sum(nil))
	return nil
}

// VerifyManifest verifies the manifest HMAC in constant time.
func VerifyManifest(key []byte, m kongproto.Manifest) bool {
	if len(key) != 32 || m.V != 1 {
		return false
	}
	got, err := hex.DecodeString(m.HMACSHA256)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(ComputeManifestCanonical(m)))
	return hmac.Equal(got, mac.Sum(nil))
}

// EnsurePrivateDir creates dir and enforces 0700 owner-only permissions as required by kong-host.
func EnsurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.Chmod(dir, 0700)
}

func WriteBytesAtomic(path string, data []byte, perm os.FileMode) error {
	return writeBytesAtomic(path, data, perm, true)
}

// WriteBytesAtomicNoSync atomically replaces path via temp-file + rename without per-file fsync
// (safe for bulk object/repo materialization where directory durability isn't required per file).
func WriteBytesAtomicNoSync(path string, data []byte, perm os.FileMode) error {
	return writeBytesAtomic(path, data, perm, false)
}

func writeBytesAtomic(path string, data []byte, perm os.FileMode, syncFile bool) error {
	dir := filepath.Dir(path)
	if syncFile {
		if err := EnsurePrivateDir(dir); err != nil {
			return err
		}
	} else {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if syncFile {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func WriteJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteBytesAtomic(path, append(data, '\n'), 0600)
}

func ReadJSONFile(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func ReadActiveSlotState(stateDir string) (kongproto.ActiveSlotState, error) {
	var st kongproto.ActiveSlotState
	err := ReadJSONFile(ActivePath(stateDir), &st)
	if errors.Is(err, os.ErrNotExist) {
		return kongproto.ActiveSlotState{ActiveSlot: kongproto.SlotFactory}, nil
	}
	if err != nil {
		return kongproto.ActiveSlotState{ActiveSlot: kongproto.SlotFactory}, err
	}
	if st.ActiveSlot == "" {
		st.ActiveSlot = kongproto.SlotFactory
	}
	return st, nil
}

func LoadFeatureIndex(stateDir string) (kongproto.FeatureIndex, error) {
	var idx kongproto.FeatureIndex
	err := ReadJSONFile(FeaturesIndexPath(stateDir), &idx)
	if errors.Is(err, os.ErrNotExist) {
		return kongproto.FeatureIndex{V: 1}, nil
	}
	if err != nil {
		return kongproto.FeatureIndex{V: 1}, err
	}
	if idx.V == 0 {
		idx.V = 1
	}
	return idx, nil
}

// LoadBaseline loads the baseline indicated by features/index.json (or latest baseline).
func LoadActiveBaseline(stateDir string) (*kongproto.Baseline, error) {
	idx, err := LoadFeatureIndex(stateDir)
	if err != nil {
		return nil, err
	}
	if idx.Base != "" {
		var b kongproto.Baseline
		if err := ReadJSONFile(BaselinePath(stateDir, idx.Base), &b); err == nil {
			return &b, nil
		}
	}
	entries, err := os.ReadDir(BaselinesDir(stateDir))
	if err != nil {
		return nil, err
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".json") {
			var b kongproto.Baseline
			if err := ReadJSONFile(filepath.Join(BaselinesDir(stateDir), ent.Name()), &b); err == nil {
				return &b, nil
			}
		}
	}
	return nil, os.ErrNotExist
}

// ListFeatures returns ordered FeaturePatches from disk.
func ListFeatures(stateDir string) ([]kongproto.FeaturePatch, error) {
	idx, err := LoadFeatureIndex(stateDir)
	if err != nil {
		return nil, err
	}
	var out []kongproto.FeaturePatch
	for _, id := range idx.Order {
		var fp kongproto.FeaturePatch
		if err := ReadJSONFile(FeaturePath(stateDir, id), &fp); err == nil {
			out = append(out, fp)
		}
	}
	return out, nil
}

func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ExtractMachOCDHash parses LC_CODE_SIGNATURE directly in pure Go (zero codesign CLI)
// and computes the SHA-256 CDHash prefix (20 bytes) matching kSecCodeInfoUnique.
func ExtractMachOCDHash(path string) (string, error) {
	mf, err := macho.Open(path)
	if err != nil {
		return "", fmt.Errorf("open mach-o: %w", err)
	}
	defer mf.Close()

	var dataOff, dataSize uint32
	for _, load := range mf.Loads {
		raw := load.Raw()
		if len(raw) < 16 {
			continue
		}
		cmd := macho.LoadCmd(mf.ByteOrder.Uint32(raw[0:4]))
		if cmd == machoCodeSigCmd {
			dataOff = mf.ByteOrder.Uint32(raw[8:12])
			dataSize = mf.ByteOrder.Uint32(raw[12:16])
			break
		}
	}
	if dataOff == 0 || dataSize < 12 {
		return "", errors.New("missing LC_CODE_SIGNATURE")
	}

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	blob := make([]byte, dataSize)
	if _, err := f.ReadAt(blob, int64(dataOff)); err != nil {
		return "", fmt.Errorf("read code signature blob: %w", err)
	}
	if binary.BigEndian.Uint32(blob[0:4]) != csMagicEmbedded {
		return "", errors.New("unexpected SuperBlob magic")
	}
	count := binary.BigEndian.Uint32(blob[8:12])
	for i := uint32(0); i < count; i++ {
		idxOff := 12 + int(i)*8
		if idxOff+8 > len(blob) {
			break
		}
		slotType := binary.BigEndian.Uint32(blob[idxOff : idxOff+4])
		offset := binary.BigEndian.Uint32(blob[idxOff+4 : idxOff+8])
		if slotType != csSlotCodeDir {
			continue
		}
		if int(offset)+16 > len(blob) {
			return "", errors.New("truncated CodeDirectory")
		}
		cdMagic := binary.BigEndian.Uint32(blob[offset : offset+4])
		cdLen := binary.BigEndian.Uint32(blob[offset+4 : offset+8])
		if cdMagic != csMagicCodeDir || int(offset+cdLen) > len(blob) {
			return "", errors.New("invalid CodeDirectory blob")
		}
		sum := sha256.Sum256(blob[offset : offset+cdLen])
		// macOS kSecCodeInfoUnique uses the first 20 bytes of SHA-256(CodeDirectory).
		return hex.EncodeToString(sum[:20]), nil
	}
	return "", errors.New("CodeDirectory slot not found in LC_CODE_SIGNATURE")
}

// RandomHex8 returns a random 8-character lowercase hex identifier.
func RandomHex8() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
