use crate::mygo::Codec;

/// Stateful Annex-B to ISO/IEC 14496-15 (avcC / hvcC + 4-byte length-prefixed
/// NAL unit) converter for Media Foundation H.264/HEVC encoder output.
#[derive(Default)]
pub struct AnnexBConverter {
    h264_sps: Vec<Vec<u8>>,
    h264_pps: Vec<Vec<u8>>,
    hevc_vps: Vec<Vec<u8>>,
    hevc_sps: Vec<Vec<u8>>,
    hevc_pps: Vec<Vec<u8>>,
}

pub struct ConvertedAccessUnit {
    pub data: Vec<u8>,
    pub keyframe: bool,
    pub config: Vec<u8>,
}

/// Splits an Annex-B byte buffer into raw NAL unit slices (3- and 4-byte start
/// codes supported, emulation prevention bytes left intact).
pub fn split_annexb_nalus(data: &[u8]) -> Vec<&[u8]> {
    let mut out = Vec::new();
    let mut nal_start: Option<usize> = None;
    let mut i = 0;
    while i + 3 <= data.len() {
        let is_start3 = data[i] == 0 && data[i + 1] == 0 && data[i + 2] == 1;
        let is_start4 = i + 4 <= data.len()
            && data[i] == 0
            && data[i + 1] == 0
            && data[i + 2] == 0
            && data[i + 3] == 1;
        if is_start4 {
            if let Some(start) = nal_start {
                if i > start {
                    out.push(&data[start..i]);
                }
            }
            i += 4;
            nal_start = Some(i);
            continue;
        }
        if is_start3 {
            if let Some(start) = nal_start {
                if i > start {
                    out.push(&data[start..i]);
                }
            }
            i += 3;
            nal_start = Some(i);
            continue;
        }
        i += 1;
    }
    if let Some(start) = nal_start {
        if start < data.len() {
            out.push(&data[start..]);
        }
    }
    out
}

fn upsert_param_set(sets: &mut Vec<Vec<u8>>, nalu: &[u8], max_count: usize) {
    if nalu.is_empty() || sets.iter().any(|existing| existing.as_slice() == nalu) {
        return;
    }
    if sets.len() >= max_count {
        sets.clear();
    }
    sets.push(nalu.to_vec());
}

fn append_length_prefixed(dst: &mut Vec<u8>, nalu: &[u8]) {
    let len = nalu.len() as u32;
    dst.extend_from_slice(&len.to_be_bytes());
    dst.extend_from_slice(nalu);
}

impl AnnexBConverter {
    pub fn convert(
        &mut self,
        codec: &Codec,
        annexb: &[u8],
        clean_point_hint: bool,
    ) -> ConvertedAccessUnit {
        let nalus = split_annexb_nalus(annexb);
        let mut out = Vec::with_capacity(annexb.len() + 16);
        let mut is_keyframe = clean_point_hint;

        if matches!(codec, Codec::CodecHEVC) {
            let mut saw_param_in_au = false;
            for nalu in nalus {
                if nalu.is_empty() {
                    continue;
                }
                let nal_type = (nalu[0] >> 1) & 0x3f;
                match nal_type {
                    32 => {
                        if !saw_param_in_au {
                            self.hevc_vps.clear();
                            self.hevc_sps.clear();
                            self.hevc_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.hevc_vps, nalu, 16);
                    }
                    33 => {
                        if !saw_param_in_au {
                            self.hevc_vps.clear();
                            self.hevc_sps.clear();
                            self.hevc_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.hevc_sps, nalu, 16);
                    }
                    34 => {
                        if !saw_param_in_au {
                            self.hevc_vps.clear();
                            self.hevc_sps.clear();
                            self.hevc_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.hevc_pps, nalu, 64);
                    }
                    16..=21 => {
                        is_keyframe = true;
                        append_length_prefixed(&mut out, nalu);
                    }
                    _ => {
                        append_length_prefixed(&mut out, nalu);
                    }
                }
            }
            let config = if is_keyframe {
                self.build_hvcc()
            } else {
                Vec::new()
            };
            ConvertedAccessUnit {
                data: out,
                keyframe: is_keyframe,
                config,
            }
        } else {
            let mut saw_param_in_au = false;
            for nalu in nalus {
                if nalu.is_empty() {
                    continue;
                }
                let nal_type = nalu[0] & 0x1f;
                match nal_type {
                    7 => {
                        if !saw_param_in_au {
                            self.h264_sps.clear();
                            self.h264_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.h264_sps, nalu, 31);
                    }
                    8 => {
                        if !saw_param_in_au {
                            self.h264_sps.clear();
                            self.h264_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.h264_pps, nalu, 255);
                    }
                    5 => {
                        is_keyframe = true;
                        append_length_prefixed(&mut out, nalu);
                    }
                    _ => {
                        append_length_prefixed(&mut out, nalu);
                    }
                }
            }
            let config = if is_keyframe {
                self.build_avcc()
            } else {
                Vec::new()
            };
            ConvertedAccessUnit {
                data: out,
                keyframe: is_keyframe,
                config,
            }
        }
    }

    /// ISO/IEC 14496-15 AVCDecoderConfigurationRecord matching Encoder.swift.
    fn build_avcc(&self) -> Vec<u8> {
        let Some(first) = self.h264_sps.first() else {
            return Vec::new();
        };
        if first.len() < 4 || self.h264_pps.is_empty() || self.h264_sps.len() > 31 {
            return Vec::new();
        }
        let mut record = Vec::with_capacity(64);
        record.push(1);
        record.push(first[1]);
        record.push(first[2]);
        record.push(first[3]);
        record.push(0xff); // 4-byte NAL length prefix (lengthSizeMinusOne = 3)
        record.push(0xe0 | (self.h264_sps.len() as u8));
        for sps in &self.h264_sps {
            if sps.len() > u16::MAX as usize {
                return Vec::new();
            }
            record.extend_from_slice(&(sps.len() as u16).to_be_bytes());
            record.extend_from_slice(sps);
        }
        let pps_count = self.h264_pps.len().min(255);
        record.push(pps_count as u8);
        for pps in self.h264_pps.iter().take(pps_count) {
            if pps.len() > u16::MAX as usize {
                return Vec::new();
            }
            record.extend_from_slice(&(pps.len() as u16).to_be_bytes());
            record.extend_from_slice(pps);
        }
        record
    }

    /// ISO/IEC 14496-15 HEVCDecoderConfigurationRecord matching Encoder.swift.
    fn build_hvcc(&self) -> Vec<u8> {
        if self.hevc_vps.is_empty() && self.hevc_sps.is_empty() && self.hevc_pps.is_empty() {
            return Vec::new();
        }
        let mut groups: Vec<(u8, &[Vec<u8>])> = Vec::with_capacity(3);
        if !self.hevc_vps.is_empty() {
            groups.push((32, &self.hevc_vps));
        }
        if !self.hevc_sps.is_empty() {
            groups.push((33, &self.hevc_sps));
        }
        if !self.hevc_pps.is_empty() {
            groups.push((34, &self.hevc_pps));
        }
        let mut record = vec![0u8; 22];
        record[0] = 1; // configurationVersion
        record[21] = 0xff; // lengthSizeMinusOne = 3 (4-byte NAL lengths)
        record.push(groups.len() as u8);
        for (nal_type, list) in groups {
            record.push(0x80 | (nal_type & 0x3f));
            record.extend_from_slice(&(list.len() as u16).to_be_bytes());
            for set in list {
                if set.len() > u16::MAX as usize {
                    return Vec::new();
                }
                record.extend_from_slice(&(set.len() as u16).to_be_bytes());
                record.extend_from_slice(set);
            }
        }
        record
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn h264_3byte_and_4byte_start_codes_build_avcc() {
        let mut conv = AnnexBConverter::default();
        let annexb = [
            0, 0, 0, 1, 0x67, 0x64, 0x00, 0x2a, 0xac, // SPS (type 7)
            0, 0, 1, 0x68, 0xee, 0x3c, 0x80,          // PPS (type 8)
            0, 0, 0, 1, 0x65, 0x88, 0x84, 0x21,       // IDR (type 5)
        ];
        let au = conv.convert(&Codec::CodecH264, &annexb, false);
        assert!(au.keyframe);
        assert_eq!(au.data, vec![0, 0, 0, 4, 0x65, 0x88, 0x84, 0x21]);
        assert_eq!(
            au.config,
            vec![
                1, 0x64, 0x00, 0x2a, 0xff, 0xe1,
                0, 5, 0x67, 0x64, 0x00, 0x2a, 0xac,
                1,
                0, 4, 0x68, 0xee, 0x3c, 0x80,
            ]
        );

        // Subsequent P-frame carries only length-prefixed VCL, no avcC.
        let p_frame = [0, 0, 0, 1, 0x41, 0x9a, 0x22];
        let p_au = conv.convert(&Codec::CodecH264, &p_frame, false);
        assert!(!p_au.keyframe);
        assert!(p_au.config.is_empty());
        assert_eq!(p_au.data, vec![0, 0, 0, 3, 0x41, 0x9a, 0x22]);

        // Subsequent IDR without inline SPS/PPS reuses cached avcC.
        let idr_only = [0, 0, 1, 0x65, 0x11];
        let idr_au = conv.convert(&Codec::CodecH264, &idr_only, false);
        assert!(idr_au.keyframe);
        assert_eq!(idr_au.config, au.config);
        assert_eq!(idr_au.data, vec![0, 0, 0, 2, 0x65, 0x11]);
    }

    #[test]
    fn hevc_builds_hvcc_and_detects_irap() {
        let mut conv = AnnexBConverter::default();
        // VPS=32 (0x40), SPS=33 (0x42), PPS=34 (0x44), IDR_W_RADL=19 (0x26)
        let annexb = [
            0, 0, 0, 1, 0x40, 0x01, 0x0c,
            0, 0, 0, 1, 0x42, 0x01, 0x01,
            0, 0, 0, 1, 0x44, 0x01, 0xc0,
            0, 0, 1, 0x26, 0x01, 0xaf, 0x01,
        ];
        let au = conv.convert(&Codec::CodecHEVC, &annexb, false);
        assert!(au.keyframe);
        assert_eq!(au.data, vec![0, 0, 0, 4, 0x26, 0x01, 0xaf, 0x01]);
        assert_eq!(au.config[0], 1);
        assert_eq!(au.config[21], 0xff);
        assert_eq!(au.config[22], 3); // 3 arrays: VPS, SPS, PPS
        assert_eq!(au.config[23], 0x80 | 32);
    }
}
