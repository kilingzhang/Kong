package remoteview

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

var propStartCode = []byte{0x00, 0x00, 0x00, 0x01}

// propAppendSets writes count-prefixed, 16-bit length-prefixed NAL units the
// way an avcC parameter-set array stores them.
func propAppendSets(out []byte, nals [][]byte) []byte {
	for _, nal := range nals {
		out = binary.BigEndian.AppendUint16(out, uint16(len(nal)))
		out = append(out, nal...)
	}
	return out
}

// propBuildAVCC encodes an AVCDecoderConfigurationRecord from structured
// parameter sets. reserved fills the three reserved bits next to the SPS count.
func propBuildAVCC(reserved byte, sps, pps [][]byte, tail []byte) []byte {
	out := []byte{0x01, 0x64, 0x00, 0x28, 0xff, reserved<<5 | byte(len(sps))}
	out = propAppendSets(out, sps)
	out = append(out, byte(len(pps)))
	out = propAppendSets(out, pps)
	return append(out, tail...)
}

type propHVCCArray struct {
	nalType byte
	topBits byte
	nals    [][]byte
}

// propBuildHVCC encodes an HEVCDecoderConfigurationRecord from a 23-byte
// header and structured NAL arrays.
func propBuildHVCC(header [23]byte, arrays []propHVCCArray) []byte {
	out := append([]byte(nil), header[:]...)
	out[0] = 1
	out[21] = out[21]&^0x03 | 0x03
	out[22] = byte(len(arrays))
	for _, arr := range arrays {
		out = append(out, arr.topBits<<6|arr.nalType&0x3f)
		out = binary.BigEndian.AppendUint16(out, uint16(len(arr.nals)))
		out = propAppendSets(out, arr.nals)
	}
	return out
}

// propLengthPrefixed encodes NAL units with 4-byte big-endian length prefixes.
func propLengthPrefixed(nals [][]byte) []byte {
	var out []byte
	for _, nal := range nals {
		out = binary.BigEndian.AppendUint32(out, uint32(len(nal)))
		out = append(out, nal...)
	}
	return out
}

// propAnnexB encodes NAL units with 4-byte Annex-B start codes.
func propAnnexB(nals [][]byte) []byte {
	var out []byte
	for _, nal := range nals {
		out = append(out, propStartCode...)
		out = append(out, nal...)
	}
	return out
}

func propEqualNALs(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func propTotalNALBytes(groups ...[][]byte) int {
	total := 0
	for _, grp := range groups {
		for _, nal := range grp {
			total += len(nal)
		}
	}
	return total
}

func propDrawNAL(t *rapid.T, label string, header byte) []byte {
	body := rapid.SliceOfN(rapid.Byte(), 0, 24).Draw(t, label)
	return append([]byte{header}, body...)
}

func propDrawSets(t *rapid.T, label string, minCount, maxCount int, nalType byte) [][]byte {
	count := rapid.IntRange(minCount, maxCount).Draw(t, label+"Count")
	out := make([][]byte, 0, count)
	for range count {
		refBits := rapid.ByteRange(0, 7).Draw(t, label+"RefBits")
		out = append(out, propDrawNAL(t, label, refBits<<5|nalType))
	}
	return out
}

// propVideoNAL is one generated NAL unit with the keyframe verdict that its
// generated type implies.
type propVideoNAL struct {
	data []byte
	idr  bool
}

// propH264Header composes an H.264 NAL header byte from its fields.
func propH264Header(nalType, refBits byte) byte { return refBits<<5 | nalType }

// propHEVCHeader composes the first HEVC NAL header byte from its fields.
func propHEVCHeader(nalType, forbidden, layerMSB byte) byte {
	return forbidden<<7 | nalType<<1 | layerMSB
}

func propDrawVideoNALs(t *rapid.T, hevc bool) []propVideoNAL {
	count := rapid.IntRange(1, 6).Draw(t, "nalCount")
	out := make([]propVideoNAL, 0, count)
	for range count {
		var header byte
		var idr bool
		if hevc {
			nalType := rapid.ByteRange(0, 63).Draw(t, "hevcType")
			header = propHEVCHeader(nalType, rapid.ByteRange(0, 1).Draw(t, "forbidden"), rapid.ByteRange(0, 1).Draw(t, "layerMSB"))
			idr = nalType >= 16 && nalType <= 21
		} else {
			nalType := rapid.ByteRange(0, 31).Draw(t, "h264Type")
			header = propH264Header(nalType, rapid.ByteRange(0, 7).Draw(t, "refBits"))
			idr = nalType == 5
		}
		body := rapid.SliceOfN(rapid.Byte(), 0, 40).Draw(t, "nalBody")
		out = append(out, propVideoNAL{data: append([]byte{header}, body...), idr: idr})
	}
	return out
}

func propSplitVideoNALs(nals []propVideoNAL) (raw [][]byte, anyIDR bool) {
	for _, nal := range nals {
		raw = append(raw, nal.data)
		anyIDR = anyIDR || nal.idr
	}
	return raw, anyIDR
}

// TestProp_ParseAVCCRoundTrip: every parameter set written into an avcC record
// is read back byte for byte and in order, whatever the reserved bits or the
// trailing profile extension bytes are, and the result never aliases the input.
func TestProp_ParseAVCCRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sps := propDrawSets(t, "sps", 1, 31, 7)
		pps := propDrawSets(t, "pps", 1, 12, 8)
		reserved := rapid.ByteRange(0, 7).Draw(t, "reserved")
		tail := rapid.SliceOfN(rapid.Byte(), 0, 8).Draw(t, "tail")
		avcc := propBuildAVCC(reserved, sps, pps, tail)

		gotSPS, gotPPS, err := ParseAVCC(avcc)
		if err != nil {
			t.Fatalf("ParseAVCC rejected a well-formed record: %v", err)
		}
		if !propEqualNALs(gotSPS, sps) || !propEqualNALs(gotPPS, pps) {
			t.Fatalf("round trip mismatch: sps %x -> %x, pps %x -> %x", sps, gotSPS, pps, gotPPS)
		}
		if total := propTotalNALBytes(gotSPS, gotPPS); total > len(avcc) {
			t.Fatalf("parsed %d NAL bytes out of a %d-byte record", total, len(avcc))
		}
		for i := range avcc {
			avcc[i] ^= 0xff
		}
		if !propEqualNALs(gotSPS, sps) || !propEqualNALs(gotPPS, pps) {
			t.Fatal("parsed parameter sets alias the input buffer")
		}
	})
}

// TestProp_ParseAVCCRejectsTruncation: no strict prefix that cuts into the
// parameter sets of a well-formed record is accepted, so a truncated config
// can never yield a silently shortened SPS or PPS.
func TestProp_ParseAVCCRejectsTruncation(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sps := propDrawSets(t, "sps", 1, 4, 7)
		pps := propDrawSets(t, "pps", 1, 4, 8)
		avcc := propBuildAVCC(7, sps, pps, nil)
		cut := rapid.IntRange(0, len(avcc)-1).Draw(t, "cut")
		gotSPS, gotPPS, err := ParseAVCC(avcc[:cut])
		// Even a cut that lands between two complete entries is malformed,
		// because the count bytes promise more entries than remain.
		if !errors.Is(err, ErrInvalidConfiguration) || gotSPS != nil || gotPPS != nil {
			t.Fatalf("truncated record: err=%v sps=%x pps=%x", err, gotSPS, gotPPS)
		}
	})
}

// TestProp_ParseHVCCRoundTrip: VPS, SPS and PPS written into an hvcC record
// come back grouped by type in record order, other NAL arrays are ignored, and
// a record without any of the three is rejected.
func TestProp_ParseHVCCRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var header [23]byte
		copy(header[:], rapid.SliceOfN(rapid.Byte(), 23, 23).Draw(t, "header"))
		arrayCount := rapid.IntRange(0, 6).Draw(t, "arrayCount")
		arrays := make([]propHVCCArray, 0, arrayCount)
		var wantVPS, wantSPS, wantPPS [][]byte
		for range arrayCount {
			arr := propHVCCArray{
				nalType: rapid.SampledFrom([]byte{32, 33, 34, 35, 39, 40}).Draw(t, "arrayType"),
				topBits: rapid.ByteRange(0, 3).Draw(t, "topBits"),
			}
			for range rapid.IntRange(0, 3).Draw(t, "nalsInArray") {
				arr.nals = append(arr.nals, propDrawNAL(t, "nal", arr.nalType<<1))
			}
			switch arr.nalType {
			case 32:
				wantVPS = append(wantVPS, arr.nals...)
			case 33:
				wantSPS = append(wantSPS, arr.nals...)
			case 34:
				wantPPS = append(wantPPS, arr.nals...)
			}
			arrays = append(arrays, arr)
		}
		hvcc := propBuildHVCC(header, arrays)

		vps, sps, pps, _, err := ParseHVCC(hvcc)
		if len(wantVPS)+len(wantSPS)+len(wantPPS) == 0 {
			if !errors.Is(err, ErrInvalidConfiguration) || vps != nil || sps != nil || pps != nil {
				t.Fatalf("record without parameter sets: err=%v vps=%x sps=%x pps=%x", err, vps, sps, pps)
			}
			return
		}
		if err != nil {
			t.Fatalf("ParseHVCC rejected a well-formed record: %v", err)
		}
		if !propEqualNALs(vps, wantVPS) || !propEqualNALs(sps, wantSPS) || !propEqualNALs(pps, wantPPS) {
			t.Fatalf("round trip mismatch: vps %x/%x sps %x/%x pps %x/%x", vps, wantVPS, sps, wantSPS, pps, wantPPS)
		}
		if total := propTotalNALBytes(vps, sps, pps); total > len(hvcc)-23 {
			t.Fatalf("parsed %d NAL bytes out of a %d-byte payload", total, len(hvcc)-23)
		}
	})
}

// TestProof_HVCCHDRFlagFollowsProfileAndBitDepth proves the 10-bit HDR verdict
// for every value of the two header bytes it reads.
// Domain: general_profile byte (256 values) x luma bit-depth byte (256 values)
// = 65536 records.
func TestProof_HVCCHDRFlagFollowsProfileAndBitDepth(t *testing.T) {
	vps := [][]byte{{0x40, 0x01}}
	cases := 0
	for profile := range 32 {
		for profileHigh := range 8 {
			for depth := range 8 {
				for depthHigh := range 32 {
					var header [23]byte
					header[1] = byte(profileHigh<<5 | profile)
					header[17] = byte(depthHigh<<3 | depth)
					_, _, _, hdr, err := ParseHVCC(propBuildHVCC(header, []propHVCCArray{{nalType: 32, nals: vps}}))
					if err != nil {
						t.Fatalf("profile=%d depth=%d: %v", profile, depth, err)
					}
					if want := profile == 2 || depth == 2; hdr != want {
						t.Fatalf("profile=%d (high %d) depthMinus8=%d (high %d): hdr=%v, want %v", profile, profileHigh, depth, depthHigh, hdr, want)
					}
					cases++
				}
			}
		}
	}
	if cases != 65536 {
		t.Fatalf("covered %d cases, want 65536", cases)
	}
}

// TestProp_BuildAnnexBParamSetsIsConcatenation: building is a homomorphism over
// concatenation, skips empty NAL units, and emits exactly 4+len bytes per
// non-empty unit.
func TestProp_BuildAnnexBParamSetsIsConcatenation(t *testing.T) {
	nalGen := rapid.SliceOfN(rapid.Byte(), 0, 12)
	groupGen := rapid.SliceOfN(nalGen, 0, 5)
	rapid.Check(t, func(t *rapid.T) {
		a := groupGen.Draw(t, "a")
		b := groupGen.Draw(t, "b")
		whole := BuildAnnexBParamSets(a, b)
		parts := append(BuildAnnexBParamSets(a), BuildAnnexBParamSets(b)...)
		if !bytes.Equal(whole, parts) {
			t.Fatalf("Build(a,b)=%x, Build(a)+Build(b)=%x", whole, parts)
		}
		var nonEmpty [][]byte
		for _, nal := range append(append([][]byte(nil), a...), b...) {
			if len(nal) > 0 {
				nonEmpty = append(nonEmpty, nal)
			}
		}
		if want := propAnnexB(nonEmpty); !bytes.Equal(whole, want) {
			t.Fatalf("Build=%x, want %x", whole, want)
		}
		if len(BuildAnnexBParamSets()) != 0 {
			t.Fatal("Build() of nothing is not empty")
		}
	})
}

// TestProp_ConvertLengthPrefixedRoundTrip: an access unit encoded with length
// prefixes converts to exactly the Annex-B encoding of the same NAL units,
// with the parameter sets in front if and only if one unit is a keyframe
// slice. The result does not depend on what the reusable buffer held before.
func TestProp_ConvertLengthPrefixedRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		hevc := rapid.Bool().Draw(t, "hevc")
		codec := "h264"
		if hevc {
			codec = "hevc"
		}
		nals, wantIDR := propSplitVideoNALs(propDrawVideoNALs(t, hevc))
		params := rapid.SliceOfN(rapid.Byte(), 0, 24).Draw(t, "params")
		au := propLengthPrefixed(nals)
		auBefore := append([]byte(nil), au...)
		paramsBefore := append([]byte(nil), params...)

		want := propAnnexB(nals)
		if wantIDR {
			want = append(append([]byte(nil), params...), want...)
		}

		dirty := rapid.SliceOfN(rapid.Byte(), 0, 256).Draw(t, "dirtyDst")
		for _, dst := range [][]byte{nil, dirty[:0], dirty} {
			out, isIDR, err := ConvertLengthPrefixedToAnnexB(dst, codec, params, au)
			if err != nil {
				t.Fatalf("convert rejected a well-formed access unit: %v", err)
			}
			if isIDR != wantIDR {
				t.Fatalf("isIDR=%v, want %v", isIDR, wantIDR)
			}
			if !bytes.Equal(out, want) {
				t.Fatalf("out=%x, want %x", out, want)
			}
			wantLen := len(au)
			if isIDR {
				wantLen += len(params)
			}
			if len(out) != wantLen {
				t.Fatalf("len(out)=%d, want %d", len(out), wantLen)
			}
			if cap(dst) >= wantLen && wantLen > 0 && &out[0] != &dst[:1][0] {
				t.Fatal("a large enough destination buffer was not reused")
			}
			for i := range out {
				out[i] = 0xa5
			}
			if !bytes.Equal(au, auBefore) || !bytes.Equal(params, paramsBefore) {
				t.Fatal("output aliases the access unit or the parameter sets")
			}
		}
	})
}

// TestProp_ConvertAcceptsOnlyWholeNALUnits: a prefix of a well-formed access
// unit converts if and only if it ends on a NAL boundary, and 1 to 4 stray
// trailing bytes always fail. A failure returns an empty buffer and no
// keyframe verdict, so a torn frame is never handed to the decoder.
func TestProp_ConvertAcceptsOnlyWholeNALUnits(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		hevc := rapid.Bool().Draw(t, "hevc")
		codec := "avc"
		if hevc {
			codec = "h265"
		}
		nals, _ := propSplitVideoNALs(propDrawVideoNALs(t, hevc))
		au := propLengthPrefixed(nals)
		boundary := make([]bool, len(au)+1)
		offset := 0
		for _, nal := range nals {
			offset += 4 + len(nal)
			boundary[offset] = true
		}
		scratch := make([]byte, 0, len(au))
		for cut := 0; cut <= len(au); cut++ {
			out, isIDR, err := ConvertLengthPrefixedToAnnexB(scratch, codec, nil, au[:cut])
			if boundary[cut] {
				if err != nil || len(out) != cut {
					t.Fatalf("cut=%d on a NAL boundary: err=%v len(out)=%d", cut, err, len(out))
				}
				continue
			}
			if !errors.Is(err, ErrKeyframeRequired) || len(out) != 0 || isIDR {
				t.Fatalf("cut=%d inside a NAL unit: err=%v len(out)=%d isIDR=%v", cut, err, len(out), isIDR)
			}
		}
		tail := rapid.SliceOfN(rapid.Byte(), 1, 4).Draw(t, "tail")
		out, isIDR, err := ConvertLengthPrefixedToAnnexB(nil, codec, nil, append(append([]byte(nil), au...), tail...))
		if !errors.Is(err, ErrKeyframeRequired) || len(out) != 0 || isIDR {
			t.Fatalf("stray tail %x: err=%v len(out)=%d isIDR=%v", tail, err, len(out), isIDR)
		}
	})
}

// TestProof_KeyframeDetectionMatchesNALType proves the keyframe verdict for
// every possible first NAL header byte of both codecs under every accepted
// codec spelling.
// Domain: H.264 (32 types x 8 reference/forbidden bit patterns = 256 headers)
// and HEVC (64 types x 2 forbidden bits x 2 layer bits = 256 headers), each
// under 6 codec spellings = 3072 access units.
func TestProof_KeyframeDetectionMatchesNALType(t *testing.T) {
	spell := func(name string) []string {
		return []string{name, strings.ToUpper(name), " \t" + name + "\n"}
	}
	params := []byte{0, 0, 0, 1, 0xaa, 0xbb}
	cases := 0
	check := func(codec string, header byte, wantIDR bool) {
		t.Helper()
		nal := []byte{header, 0x80}
		out, isIDR, err := ConvertLengthPrefixedToAnnexB(nil, codec, params, propLengthPrefixed([][]byte{nal}))
		if err != nil {
			t.Fatalf("codec=%q header=%#02x: %v", codec, header, err)
		}
		if isIDR != wantIDR {
			t.Fatalf("codec=%q header=%#02x: isIDR=%v, want %v", codec, header, isIDR, wantIDR)
		}
		want := propAnnexB([][]byte{nal})
		if wantIDR {
			want = append(append([]byte(nil), params...), want...)
		}
		if !bytes.Equal(out, want) {
			t.Fatalf("codec=%q header=%#02x: out=%x, want %x", codec, header, out, want)
		}
		cases++
	}
	for _, codec := range append(spell("h264"), spell("avc")...) {
		for nalType := range 32 {
			for refBits := range 8 {
				check(codec, propH264Header(byte(nalType), byte(refBits)), nalType == 5)
			}
		}
	}
	for _, codec := range append(spell("hevc"), spell("h265")...) {
		for nalType := range 64 {
			for forbidden := range 2 {
				for layerMSB := range 2 {
					check(codec, propHEVCHeader(byte(nalType), byte(forbidden), byte(layerMSB)), nalType >= 16 && nalType <= 21)
				}
			}
		}
	}
	if cases != 3072 {
		t.Fatalf("covered %d cases, want 3072", cases)
	}
}

// TestProof_ConvertAccessUnitSizeBounds proves the size gate at its edges.
// Domain: access unit sizes {0, 1, 2, 3, 4, 4 MiB, 4 MiB + 1} = 7 sizes.
func TestProof_ConvertAccessUnitSizeBounds(t *testing.T) {
	single := func(size int) []byte {
		au := make([]byte, size)
		if size >= 5 {
			binary.BigEndian.PutUint32(au, uint32(size-4))
			au[4] = 0x41
		}
		return au
	}
	for _, size := range []int{0, 1, 2, 3, 4, maxAccessUnitBytes + 1} {
		out, isIDR, err := ConvertLengthPrefixedToAnnexB(nil, "h264", nil, single(size))
		if !errors.Is(err, ErrKeyframeRequired) || len(out) != 0 || isIDR {
			t.Fatalf("size=%d: err=%v len(out)=%d isIDR=%v", size, err, len(out), isIDR)
		}
	}
	out, _, err := ConvertLengthPrefixedToAnnexB(nil, "h264", nil, single(maxAccessUnitBytes))
	if err != nil || len(out) != maxAccessUnitBytes {
		t.Fatalf("size=%d: err=%v len(out)=%d", maxAccessUnitBytes, err, len(out))
	}
}

func FuzzParseAVCC(f *testing.F) {
	sps := []byte{0x67, 0x64, 0x00, 0x28, 0xac, 0xd9}
	pps := []byte{0x68, 0xee, 0x3c, 0x80}
	valid := propBuildAVCC(7, [][]byte{sps}, [][]byte{pps}, nil)
	f.Add(valid)
	f.Add(valid[:len(valid)-1])
	f.Add(propBuildAVCC(0, [][]byte{sps, sps}, [][]byte{pps, pps, pps}, []byte{0xfc, 0xf8, 0xf8, 0x00}))
	f.Add([]byte{})
	f.Add([]byte{1, 0, 0, 0, 3, 0xff, 0xff, 0xff})
	f.Add([]byte{1, 0, 0, 0, 3, 1, 0, 1, 0x67, 0xff, 0xff, 0xff})
	f.Add(propBuildAVCC(7, [][]byte{pps}, [][]byte{sps}, nil)) // parameter sets stored under the wrong type
	f.Fuzz(func(t *testing.T, data []byte) {
		sps, pps, err := ParseAVCC(data)
		if err != nil {
			if !errors.Is(err, ErrInvalidConfiguration) || sps != nil || pps != nil {
				t.Fatalf("failure leaked results: err=%v sps=%x pps=%x", err, sps, pps)
			}
			return
		}
		if len(sps) == 0 || len(pps) == 0 || len(sps) != int(data[5]&0x1f) {
			t.Fatalf("accepted record with sps=%d pps=%d, count byte %#02x", len(sps), len(pps), data[5])
		}
		for _, nal := range sps {
			if len(nal) == 0 || nal[0]&0x1f != 7 {
				t.Fatalf("SPS entry %x is not a type 7 NAL", nal)
			}
		}
		for _, nal := range pps {
			if len(nal) == 0 || nal[0]&0x1f != 8 {
				t.Fatalf("PPS entry %x is not a type 8 NAL", nal)
			}
		}
		// Re-encoding what was parsed must reproduce the bytes that were read.
		rebuilt := propAppendSets(append([]byte(nil), data[:6]...), sps)
		rebuilt = propAppendSets(append(rebuilt, byte(len(pps))), pps)
		if len(rebuilt) > len(data) || !bytes.Equal(rebuilt, data[:len(rebuilt)]) {
			t.Fatalf("parse/encode mismatch: input %x, re-encoded %x", data, rebuilt)
		}
	})
}

func FuzzParseHVCC(f *testing.F) {
	var header [23]byte
	header[1] = 2
	valid := propBuildHVCC(header, []propHVCCArray{
		{nalType: 32, nals: [][]byte{{0x40, 0x01, 0x0c}}},
		{nalType: 33, nals: [][]byte{{0x42, 0x01, 0x01}}},
		{nalType: 34, nals: [][]byte{{0x44, 0x01, 0xc0}}},
	})
	f.Add(valid)
	f.Add(valid[:len(valid)-2])
	f.Add(propBuildHVCC(header, []propHVCCArray{{nalType: 39, topBits: 2, nals: [][]byte{{0x4e, 0x01}}}}))
	f.Add(propBuildHVCC(header, nil))
	f.Add(append(append([]byte(nil), valid[:22]...), 0xff, 0x20, 0xff, 0xff, 0xff, 0xff))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		vps, sps, pps, hdr, err := ParseHVCC(data)
		if err != nil {
			if !errors.Is(err, ErrInvalidConfiguration) || vps != nil || sps != nil || pps != nil || hdr {
				t.Fatalf("failure leaked results: err=%v vps=%x sps=%x pps=%x hdr=%v", err, vps, sps, pps, hdr)
			}
			return
		}
		count := len(vps) + len(sps) + len(pps)
		if count == 0 {
			t.Fatal("accepted a record without any parameter set")
		}
		for _, grp := range [][][]byte{vps, sps, pps} {
			for _, nal := range grp {
				if len(nal) == 0 {
					t.Fatal("accepted an empty parameter set")
				}
			}
		}
		if total := propTotalNALBytes(vps, sps, pps) + 2*count; total > len(data)-23 {
			t.Fatalf("parsed %d bytes of parameter sets out of a %d-byte payload", total, len(data)-23)
		}
	})
}

func FuzzConvertLengthPrefixedToAnnexB(f *testing.F) {
	idr := propLengthPrefixed([][]byte{{0x06, 0x05}, {0x65, 0x88, 0x84}})
	params := []byte{0, 0, 0, 1, 0x67, 0x64, 0, 0, 0, 1, 0x68, 0xee}
	f.Add("h264", params, idr)
	f.Add("avc", params, propLengthPrefixed([][]byte{{0x41, 0x9a}}))
	f.Add("hevc", params, propLengthPrefixed([][]byte{{0x26, 0x01, 0xaf}}))
	f.Add(" H265 ", []byte{}, propLengthPrefixed([][]byte{{0x02, 0x01}}))
	f.Add("h264", params, []byte{0x00, 0x00, 0x00, 0x99, 0x65})
	f.Add("h264", params, []byte{0xff, 0xff, 0xff, 0xff, 0x65})
	f.Add("h264", params, []byte{0x00, 0x00, 0x00, 0x00, 0x65})
	f.Add("vp9", params, idr)
	f.Add("", []byte{}, []byte{})
	f.Fuzz(func(t *testing.T, codec string, params, au []byte) {
		out, isIDR, err := ConvertLengthPrefixedToAnnexB(nil, codec, params, au)
		if err != nil {
			if len(out) != 0 || isIDR {
				t.Fatalf("failure leaked output: err=%v len(out)=%d isIDR=%v", err, len(out), isIDR)
			}
			if !errors.Is(err, ErrKeyframeRequired) && !errors.Is(err, ErrInvalidConfiguration) {
				t.Fatalf("unexpected error %v", err)
			}
			return
		}
		prefix := 0
		if isIDR {
			prefix = len(params)
		}
		if len(out) != prefix+len(au) {
			t.Fatalf("len(out)=%d, want %d parameter bytes + %d access unit bytes", len(out), prefix, len(au))
		}
		if !bytes.Equal(out[:prefix], params[:prefix]) || !bytes.Equal(out[prefix:prefix+4], propStartCode) {
			t.Fatalf("output does not start with parameter sets and a start code: %x", out)
		}
		if out[prefix+4] != au[4] {
			t.Fatalf("first NAL header changed from %#02x to %#02x", au[4], out[prefix+4])
		}
		dirty := bytes.Repeat([]byte{0x5a}, len(out)+7)
		again, againIDR, err := ConvertLengthPrefixedToAnnexB(dirty, codec, params, au)
		if err != nil || againIDR != isIDR || !bytes.Equal(again, out) {
			t.Fatalf("reusing a dirty buffer changed the result: err=%v isIDR=%v out=%x want %x", err, againIDR, again, out)
		}
	})
}
