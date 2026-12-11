//go:build !ios && !android

package claude

import (
	"encoding/base64"
	"fmt"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"strings"
)

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeded %d byte limit", maxBytes)
	}
	return data, nil
}

type claudeImageCandidate struct {
	path string
	mime string
}

type claudeAttachmentCollector struct {
	budget           *protocol.AttachmentBudget
	reservationKey   string
	totalBase64Bytes int64
	mediaBlocks      []map[string]any
	fileRefs         []string
}

func (c *claudeAttachmentCollector) appendImage(path, explicitMime string) bool {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return false
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return false
	}
	estB64 := protocol.Base64EncodedBlockBytes(info.Size())
	if c.totalBase64Bytes+estB64 > protocol.MaxAttachmentBase64Bytes {
		return false
	}
	data, err := readBoundedFile(clean, protocol.MaxAttachmentBase64Bytes)
	if err != nil || len(data) == 0 {
		return false
	}
	mt := protocol.ResolveImageMime(data, explicitMime, clean)
	if mt == "" {
		return false
	}
	actualB64 := protocol.Base64EncodedBlockBytes(int64(len(data)))
	if c.totalBase64Bytes+actualB64 > protocol.MaxAttachmentBase64Bytes {
		return false
	}
	if c.budget != nil && !c.budget.ReserveBytes(c.reservationKey, actualB64) {
		return false
	}
	c.totalBase64Bytes += actualB64
	c.mediaBlocks = append(c.mediaBlocks, map[string]any{
		"type": "image",
		"source": map[string]any{
			"type":       "base64",
			"media_type": mt,
			"data":       base64.StdEncoding.EncodeToString(data),
		},
	})
	return true
}

func (c *claudeAttachmentCollector) appendPDF(path string) bool {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return false
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > protocol.MaxPDFBytes {
		return false
	}
	estB64 := protocol.Base64EncodedBlockBytes(info.Size())
	if c.totalBase64Bytes+estB64 > protocol.MaxAttachmentBase64Bytes {
		return false
	}
	data, err := readBoundedFile(clean, protocol.MaxPDFBytes)
	if err != nil || len(data) == 0 {
		return false
	}
	pages, okPages := protocol.EstimatePDFPages(data)
	if !okPages || pages <= 0 {
		return false
	}
	actualB64 := protocol.Base64EncodedBlockBytes(int64(len(data)))
	if c.totalBase64Bytes+actualB64 > protocol.MaxAttachmentBase64Bytes {
		return false
	}
	if c.budget != nil && !c.budget.ReservePDF(c.reservationKey, pages, actualB64) {
		return false
	}
	if c.budget == nil && pages > protocol.MaxSessionPDFPages {
		return false
	}
	c.totalBase64Bytes += actualB64
	c.mediaBlocks = append(c.mediaBlocks, map[string]any{
		"type": "document",
		"source": map[string]any{
			"type":       "base64",
			"media_type": "application/pdf",
			"data":       base64.StdEncoding.EncodeToString(data),
		},
	})
	return true
}

func buildClaudeUserContentWithBudget(req agentsvc.ProviderTurnRequest, skillTargets map[string]protocol.SkillTarget, budget *protocol.AttachmentBudget, reservationKey string) any {
	baseText, mentionsFrom := buildClaudePromptTextWithOffset(req)
	collector := claudeAttachmentCollector{
		budget:         budget,
		reservationKey: reservationKey,
	}

	textBytes := int64(len(baseText))
	if textBytes > 0 {
		collector.totalBase64Bytes += textBytes
		if budget != nil {
			_ = budget.ReserveBytes(reservationKey, textBytes)
		}
	}

	imageCandidates, pdfCandidates, otherFileCandidates, urlRefs := collectClaudeAttachmentCandidates(req)
	collector.fileRefs = append(collector.fileRefs, urlRefs...)

	for _, img := range imageCandidates {
		if collector.appendImage(img.path, img.mime) {
			collector.fileRefs = append(collector.fileRefs, fmt.Sprintf("[Attached image is saved at: %s]", img.path))
		} else {
			collector.fileRefs = append(collector.fileRefs, img.path)
		}
	}
	for _, pdfPath := range pdfCandidates {
		if collector.appendPDF(pdfPath) {
			collector.fileRefs = append(collector.fileRefs, fmt.Sprintf("[Attached PDF is saved at: %s]", pdfPath))
		} else {
			collector.fileRefs = append(collector.fileRefs, pdfPath)
		}
	}
	for _, fp := range otherFileCandidates {
		if sidecar := protocol.ExtractDocumentTextSidecar(fp); sidecar != "" {
			collector.fileRefs = append(collector.fileRefs, fmt.Sprintf("%s (extracted text saved at: %s)", fp, sidecar))
		} else {
			collector.fileRefs = append(collector.fileRefs, fp)
		}
	}

	return assembleClaudeUserContent(baseText, mentionsFrom, req.Skills, skillTargets, collector.mediaBlocks, collector.fileRefs)
}

func collectClaudeAttachmentCandidates(req agentsvc.ProviderTurnRequest) (imageCandidates []claudeImageCandidate, pdfCandidates, otherFileCandidates, fileRefs []string) {
	seenPaths := make(map[string]bool)
	for _, m := range req.Media {
		p := strings.TrimSpace(m.Path)
		if p != "" {
			seenPaths[p] = true
		}
		switch m.Kind {
		case agentproto.MediaKindLocalImage:
			if p != "" {
				imageCandidates = append(imageCandidates, claudeImageCandidate{path: p, mime: m.MimeType})
			}
		case agentproto.MediaKindFile:
			if strings.EqualFold(filepath.Ext(p), ".pdf") || strings.EqualFold(m.MimeType, "application/pdf") {
				if p != "" {
					pdfCandidates = append(pdfCandidates, p)
				}
			} else if p != "" {
				otherFileCandidates = append(otherFileCandidates, p)
			}
		default:
			if p != "" {
				otherFileCandidates = append(otherFileCandidates, p)
			} else if u := strings.TrimSpace(m.URL); u != "" {
				fileRefs = append(fileRefs, u)
			}
		}
	}
	for _, att := range req.Attachments {
		p := strings.TrimSpace(att)
		if p == "" || seenPaths[p] {
			continue
		}
		seenPaths[p] = true
		if protocol.NormalizeImageMime("", p) != "" {
			imageCandidates = append(imageCandidates, claudeImageCandidate{path: p})
		} else if strings.EqualFold(filepath.Ext(p), ".pdf") {
			pdfCandidates = append(pdfCandidates, p)
		} else {
			otherFileCandidates = append(otherFileCandidates, p)
		}
	}
	return imageCandidates, pdfCandidates, otherFileCandidates, fileRefs
}

func mergeClaudeSkillTargetsForTurn(skillTargets map[string]protocol.SkillTarget, reqSkills []agentproto.SkillInput, baseText string, mentionsFrom int) (map[string]protocol.SkillTarget, string) {
	if len(reqSkills) == 0 {
		return skillTargets, baseText
	}
	merged := make(map[string]protocol.SkillTarget, len(skillTargets)+len(reqSkills))
	for k, v := range skillTargets {
		merged[k] = v
	}
	var chipNames []string
	for _, sk := range reqSkills {
		name := strings.TrimSpace(sk.Name)
		if name == "" {
			continue
		}
		name = normalizeClaudeSkillChipName(name)
		pth := strings.TrimSpace(sk.Path)
		if existing, exists := merged[name]; !exists {
			merged[name] = protocol.SkillTarget{
				Path:               pth,
				UserInvocationOnly: sk.UserInvocationOnly,
				CommandName:        protocol.InferPluginCommandName(name, pth),
			}
		} else {
			if sk.UserInvocationOnly && !existing.UserInvocationOnly {
				existing.UserInvocationOnly = true
			}
			if existing.Path == "" && pth != "" {
				existing.Path = pth
			}
			if existing.CommandName == "" {
				existing.CommandName = protocol.InferPluginCommandName(name, existing.Path)
			}
			merged[name] = existing
		}
		chipNames = append(chipNames, name)
	}
	return merged, protocol.InjectUnmentionedChipSkills(baseText, mentionsFrom, chipNames, merged)
}

// normalizeClaudeSkillChipName maps the legacy synthetic agents-skills:
// prefix back to the skill's real name. Claude exposes universal skills
// through the projected plugin as agents:<name>, while native skills use the
// bare name; agents-skills: was never a valid Claude command.
func normalizeClaudeSkillChipName(name string) string {
	if bare, ok := strings.CutPrefix(name, "agents-skills:"); ok && bare != "" {
		return bare
	}
	return name
}

func assembleClaudeUserContent(baseText string, mentionsFrom int, reqSkills []agentproto.SkillInput, skillTargets map[string]protocol.SkillTarget, mediaBlocks []map[string]any, fileRefs []string) any {
	var fileRefBlock string
	if len(fileRefs) > 0 {
		var refBuf strings.Builder
		refBuf.WriteString("Attached files:\n")
		for _, p := range fileRefs {
			refBuf.WriteString("- ")
			refBuf.WriteString(p)
			refBuf.WriteByte('\n')
		}
		fileRefBlock = strings.TrimRight(refBuf.String(), "\n")
	}

	skillTargets, baseText = mergeClaudeSkillTargetsForTurn(skillTargets, reqSkills, baseText, mentionsFrom)

	dispatch := protocol.PlanSkillDispatchFrom(baseText, mentionsFrom, skillTargets)
	if fileRefBlock != "" {
		if dispatch != nil {
			if dispatch.LeadingText != "" {
				dispatch.LeadingText = dispatch.LeadingText + "\n\n" + fileRefBlock
			} else if dispatch.CommandText != "" {
				dispatch.CommandText = dispatch.CommandText + "\n\n" + fileRefBlock
			} else {
				dispatch.LeadingText = fileRefBlock
			}
		} else if strings.TrimSpace(baseText) == "" {
			baseText = fileRefBlock
		} else {
			baseText = baseText + "\n\n" + fileRefBlock
		}
	}

	if len(mediaBlocks) == 0 {
		if dispatch == nil {
			return baseText
		}
		switch {
		case dispatch.LeadingText != "" && dispatch.CommandText == "":
			return dispatch.LeadingText
		case dispatch.LeadingText == "" && dispatch.CommandText != "":
			return dispatch.CommandText
		case dispatch.LeadingText == "" && dispatch.CommandText == "":
			return baseText
		}
	}

	blocks := make([]map[string]any, 0, len(mediaBlocks)+2)
	blocks = append(blocks, mediaBlocks...)
	if dispatch != nil {
		if dispatch.LeadingText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": dispatch.LeadingText})
		}
		if dispatch.CommandText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": dispatch.CommandText})
		}
	} else if baseText != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": baseText})
	}
	return blocks
}
