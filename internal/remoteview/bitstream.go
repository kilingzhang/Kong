package remoteview

import (
	"encoding/binary"
	"strings"
)

const (
	maxAccessUnitBytes = 4 * 1024 * 1024
)

// ParseAVCC parses an ISO/IEC 14496-15 AVCDecoderConfigurationRecord (avcC)
// expecting 4-byte NAL length prefixes and extracts SPS (NAL type 7) and PPS
// (NAL type 8) parameter sets.
func ParseAVCC(avcc []byte) (sps, pps [][]byte, err error) {
	if len(avcc) < 7 || avcc[0] != 1 || (avcc[4]&0x03) != 3 {
		return nil, nil, ErrInvalidConfiguration
	}
	offset := 6
	readSets := func(count int, wantNAL uint8) ([][]byte, error) {
		out := make([][]byte, 0, count)
		for range count {
			if len(avcc)-offset < 3 {
				return nil, ErrInvalidConfiguration
			}
			size := int(binary.BigEndian.Uint16(avcc[offset : offset+2]))
			offset += 2
			if size <= 0 || len(avcc)-offset < size || (avcc[offset]&0x1f) != wantNAL {
				return nil, ErrInvalidConfiguration
			}
			nal := make([]byte, size)
			copy(nal, avcc[offset:offset+size])
			out = append(out, nal)
			offset += size
		}
		return out, nil
	}

	spsCount := int(avcc[5] & 0x1f)
	if spsCount == 0 {
		return nil, nil, ErrInvalidConfiguration
	}
	sps, err = readSets(spsCount, 7)
	if err != nil {
		return nil, nil, err
	}
	if offset >= len(avcc) || avcc[offset] == 0 {
		return nil, nil, ErrInvalidConfiguration
	}
	ppsCount := int(avcc[offset])
	offset++
	pps, err = readSets(ppsCount, 8)
	if err != nil {
		return nil, nil, err
	}
	return sps, pps, nil
}

// ParseHVCC parses an ISO/IEC 14496-15 HEVCDecoderConfigurationRecord (hvcC)
// expecting 4-byte NAL length prefixes and extracts VPS (32), SPS (33), and PPS (34).
func ParseHVCC(hvcc []byte) (vps, sps, pps [][]byte, is10BitHDR bool, err error) {
	if len(hvcc) < 23 || hvcc[0] != 1 || (hvcc[21]&0x03) != 3 {
		return nil, nil, nil, false, ErrInvalidConfiguration
	}
	is10BitHDR = (hvcc[1]&0x1f) == 2 || (hvcc[17]&0x07) == 2
	numArrays := int(hvcc[22])
	offset := 23
	for range numArrays {
		if len(hvcc)-offset < 3 {
			return nil, nil, nil, false, ErrInvalidConfiguration
		}
		nalType := hvcc[offset] & 0x3f
		numNalus := int(binary.BigEndian.Uint16(hvcc[offset+1 : offset+3]))
		offset += 3
		for range numNalus {
			if len(hvcc)-offset < 2 {
				return nil, nil, nil, false, ErrInvalidConfiguration
			}
			size := int(binary.BigEndian.Uint16(hvcc[offset : offset+2]))
			offset += 2
			if size <= 0 || len(hvcc)-offset < size {
				return nil, nil, nil, false, ErrInvalidConfiguration
			}
			switch nalType {
			case 32, 33, 34:
				nal := make([]byte, size)
				copy(nal, hvcc[offset:offset+size])
				switch nalType {
				case 32:
					vps = append(vps, nal)
				case 33:
					sps = append(sps, nal)
				case 34:
					pps = append(pps, nal)
				}
			}
			offset += size
		}
	}
	if len(vps)+len(sps)+len(pps) == 0 {
		return nil, nil, nil, false, ErrInvalidConfiguration
	}
	return vps, sps, pps, is10BitHDR, nil
}

// BuildAnnexBParamSets formats parameter set NAL units with 4-byte Annex-B start codes.
func BuildAnnexBParamSets(groups ...[][]byte) []byte {
	total := 0
	for _, grp := range groups {
		for _, nal := range grp {
			if len(nal) > 0 {
				total += 4 + len(nal)
			}
		}
	}
	out := make([]byte, 0, total)
	for _, grp := range groups {
		for _, nal := range grp {
			if len(nal) == 0 {
				continue
			}
			out = append(out, 0x00, 0x00, 0x00, 0x01)
			out = append(out, nal...)
		}
	}
	return out
}

// ConvertLengthPrefixedToAnnexB converts a 4-byte length-prefixed AVCC/HVCC access
// unit into an Annex-B byte stream, prepending paramSetsAnnexB whenever the access
// unit contains an IDR/IRAP slice.
func ConvertLengthPrefixedToAnnexB(dst []byte, codec string, paramSetsAnnexB, au []byte) (out []byte, isIDR bool, err error) {
	if len(au) < 5 || len(au) > maxAccessUnitBytes {
		return dst[:0], false, ErrKeyframeRequired
	}
	var isHEVC bool
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "h264", "avc":
	case "hevc", "h265":
		isHEVC = true
	default:
		return dst[:0], false, ErrInvalidConfiguration
	}

	offset := 0
	nalCount := 0
	for offset < len(au) {
		if len(au)-offset < 5 {
			return dst[:0], false, ErrKeyframeRequired
		}
		nLen := int(binary.BigEndian.Uint32(au[offset : offset+4]))
		offset += 4
		if nLen <= 0 || len(au)-offset < nLen {
			return dst[:0], false, ErrKeyframeRequired
		}
		if isHEVC {
			nalType := (au[offset] >> 1) & 0x3f
			if nalType >= 16 && nalType <= 21 {
				isIDR = true
			}
		} else if (au[offset] & 0x1f) == 5 {
			isIDR = true
		}
		nalCount++
		offset += nLen
	}
	if nalCount == 0 {
		return dst[:0], false, ErrKeyframeRequired
	}

	needCap := len(au)
	if isIDR {
		needCap += len(paramSetsAnnexB)
	}
	if cap(dst) < needCap {
		out = make([]byte, 0, needCap)
	} else {
		out = dst[:0]
	}
	if isIDR && len(paramSetsAnnexB) > 0 {
		out = append(out, paramSetsAnnexB...)
	}

	offset = 0
	for offset < len(au) {
		nLen := int(binary.BigEndian.Uint32(au[offset : offset+4]))
		offset += 4
		out = append(out, 0x00, 0x00, 0x00, 0x01)
		out = append(out, au[offset:offset+nLen]...)
		offset += nLen
	}
	return out, isIDR, nil
}
