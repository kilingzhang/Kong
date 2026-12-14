//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/translate"
)

type requestTextTarget uint8

const (
	requestTargetReason requestTextTarget = iota + 1
	requestTargetQuestionHeader
	requestTargetQuestionBody
	requestTargetOptionLabel
	requestTargetOptionDesc
	requestTargetFieldTitle
	requestTargetFieldDesc
	requestTargetFieldOptionLabel
)

type requestTextSlot struct {
	Target   requestTextTarget
	QIdx     int
	OptIdx   int
	FieldIdx int
	Unique   int
}

type requestTranslationPlan struct {
	Reason         string
	Questions      []agentproto.PendingQuestion
	Fields         []agentproto.ElicitationField
	Slots          []requestTextSlot
	UniqueTexts    []string
	SourceDigest   string
	AnswerOrigHash string
}

func requestFlightKey(sessionID, reqID string) string {
	return "req:" + strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(reqID)
}

func requestShouldTranslateText(s string) bool {
	trimmed := strings.TrimSpace(s)
	return trimmed != "" && translate.ShouldTranslateReply(trimmed)
}

func buildRequestTranslationPlan(
	reason string,
	questions []agentproto.PendingQuestion,
	fields []agentproto.ElicitationField,
) (requestTranslationPlan, bool) {
	plan := requestTranslationPlan{
		Reason:    reason,
		Questions: questions,
		Fields:    fields,
	}
	indexByText := make(map[string]int)
	add := func(raw string, target requestTextTarget, qi, oi, fi int) {
		trimmed := strings.TrimSpace(raw)
		if !requestShouldTranslateText(trimmed) {
			return
		}
		uIdx, ok := indexByText[trimmed]
		if !ok {
			uIdx = len(plan.UniqueTexts)
			indexByText[trimmed] = uIdx
			plan.UniqueTexts = append(plan.UniqueTexts, trimmed)
		}
		plan.Slots = append(plan.Slots, requestTextSlot{
			Target:   target,
			QIdx:     qi,
			OptIdx:   oi,
			FieldIdx: fi,
			Unique:   uIdx,
		})
	}

	add(reason, requestTargetReason, -1, -1, -1)
	for qi, q := range questions {
		if strings.TrimSpace(q.Header) != strings.TrimSpace(q.ID) {
			add(q.Header, requestTargetQuestionHeader, qi, -1, -1)
		}
		add(q.Question, requestTargetQuestionBody, qi, -1, -1)
		for oi, opt := range q.Options {
			add(opt.Label, requestTargetOptionLabel, qi, oi, -1)
			if strings.TrimSpace(opt.Description) != strings.TrimSpace(opt.Label) {
				add(opt.Description, requestTargetOptionDesc, qi, oi, -1)
			}
		}
	}
	for fi, f := range fields {
		if strings.TrimSpace(f.Title) != strings.TrimSpace(f.Name) {
			add(f.Title, requestTargetFieldTitle, -1, -1, fi)
		}
		add(f.Description, requestTargetFieldDesc, -1, -1, fi)
		for oi, opt := range f.Options {
			add(opt.Label, requestTargetFieldOptionLabel, -1, oi, fi)
		}
	}
	if len(plan.UniqueTexts) == 0 {
		return requestTranslationPlan{}, false
	}
	parts := make([]string, 0, len(plan.UniqueTexts)+1)
	parts = append(parts, "req_digest")
	parts = append(parts, plan.UniqueTexts...)
	plan.SourceDigest = hashTranslationCacheParts(parts...)
	return plan, true
}

// PendingRequestNeedsTranslation reports whether req contains prose suitable for en->zh translation.
func PendingRequestNeedsTranslation(req agentproto.PendingRequest) bool {
	_, ok := buildRequestTranslationPlan(req.Reason, req.Questions, req.ElicitationFields)
	return ok
}

// AnsweredInputNeedsTranslation reports whether rec contains question/option prose suitable for en->zh translation.
func AnsweredInputNeedsTranslation(rec agentproto.AnsweredInputRecord) bool {
	_, ok := buildRequestTranslationPlan("", rec.Questions, nil)
	return ok
}

func hasReadyQuestionTranslation(ov *agentproto.TurnItemOverlay, rec agentproto.AnsweredInputRecord) bool {
	if ov == nil || ov.Status != "ready" {
		return false
	}
	return len(ov.Questions) > 0 || !AnsweredInputNeedsTranslation(rec)
}

func (p requestTranslationPlan) contentHash(provKey string) string {
	return translate.ContentHash(provKey, "req->zh", p.SourceDigest)
}

func (p requestTranslationPlan) buildOverlay(
	translatedUnique []string,
	tr kongproto.NodeTranslationServiceConfig,
	provKey string,
) agentproto.TurnItemOverlay {
	ov := agentproto.TurnItemOverlay{
		PluginID:    kongrpc.TranslationPluginID,
		Kind:        "request_translation",
		Status:      "ready",
		SourceLang:  tr.Plugin.TargetLang,
		TargetLang:  tr.Plugin.SourceLang,
		ProviderKey: provKey,
		UpdatedAtMs: time.Now().UnixMilli(),
	}
	var qTrans []agentproto.QuestionTranslation
	var fTrans []agentproto.ElicitationFieldTranslation
	ensureQuestions := func() {
		if qTrans != nil || len(p.Questions) == 0 {
			return
		}
		qTrans = make([]agentproto.QuestionTranslation, len(p.Questions))
		for i, q := range p.Questions {
			qTrans[i].ID = q.ID
			if len(q.Options) > 0 {
				qTrans[i].Options = make([]agentproto.QuestionOptionTranslation, len(q.Options))
			}
		}
	}
	ensureFields := func() {
		if fTrans != nil || len(p.Fields) == 0 {
			return
		}
		fTrans = make([]agentproto.ElicitationFieldTranslation, len(p.Fields))
		for i, f := range p.Fields {
			fTrans[i].Name = f.Name
			if len(f.Options) > 0 {
				fTrans[i].OptionLabels = make([]string, len(f.Options))
			}
		}
	}

	firstQuestionSummary := ""
	for _, slot := range p.Slots {
		if slot.Unique < 0 || slot.Unique >= len(translatedUnique) {
			continue
		}
		val := strings.TrimSpace(translatedUnique[slot.Unique])
		if val == "" {
			continue
		}
		switch slot.Target {
		case requestTargetReason:
			ov.Reason = val
		case requestTargetQuestionHeader:
			ensureQuestions()
			qTrans[slot.QIdx].Header = val
		case requestTargetQuestionBody:
			ensureQuestions()
			qTrans[slot.QIdx].Question = val
			if firstQuestionSummary == "" {
				firstQuestionSummary = val
			}
		case requestTargetOptionLabel:
			ensureQuestions()
			qTrans[slot.QIdx].Options[slot.OptIdx].Label = val
		case requestTargetOptionDesc:
			ensureQuestions()
			qTrans[slot.QIdx].Options[slot.OptIdx].Description = val
		case requestTargetFieldTitle:
			ensureFields()
			fTrans[slot.FieldIdx].Title = val
		case requestTargetFieldDesc:
			ensureFields()
			fTrans[slot.FieldIdx].Description = val
		case requestTargetFieldOptionLabel:
			ensureFields()
			fTrans[slot.FieldIdx].OptionLabels[slot.OptIdx] = val
		}
	}
	ov.Questions = qTrans
	ov.ElicitationFields = fTrans
	if ov.Reason != "" {
		ov.Translated = ov.Reason
	} else {
		ov.Translated = firstQuestionSummary
	}
	return ov
}

// TranslatePendingRequestAsync translates a PendingRequest's questions, options,
// elicitation fields, and reason in the background with shared context.
func (tp *translatePlugin) TranslatePendingRequestAsync(req agentproto.PendingRequest, force bool) {
	_, _ = tp.translatePendingRequest(req, force)
}

// TranslateAnsweredInputAsync translates an AnsweredInputRecord's questions and options
// when an answer card has not yet received a request translation overlay.
func (tp *translatePlugin) TranslateAnsweredInputAsync(sessionID string, rec agentproto.AnsweredInputRecord, force bool) {
	_, _ = tp.translateAnsweredInput(sessionID, rec, force)
}

func (tp *translatePlugin) translatePendingRequest(req agentproto.PendingRequest, force bool) (*agentproto.TurnItemOverlay, bool) {
	plan, ok := buildRequestTranslationPlan(req.Reason, req.Questions, req.ElicitationFields)
	if !ok {
		return nil, false
	}
	return tp.runRequestTranslationPlan(req.SessionID, req.ID, plan, force)
}

func (tp *translatePlugin) translateAnsweredInput(sessionID string, rec agentproto.AnsweredInputRecord, force bool) (*agentproto.TurnItemOverlay, bool) {
	sid := strings.TrimSpace(sessionID)
	reqID := strings.TrimSpace(rec.ID)
	if reqID == "" {
		reqID = strings.TrimPrefix(strings.TrimSpace(rec.ItemID), "answered-input:")
	}
	plan, ok := buildRequestTranslationPlan("", rec.Questions, nil)
	if !ok {
		return nil, false
	}
	return tp.runRequestTranslationPlan(sid, reqID, plan, force)
}

func (tp *translatePlugin) runRequestTranslationPlan(
	sessionID, reqID string,
	plan requestTranslationPlan,
	force bool,
) (*agentproto.TurnItemOverlay, bool) {
	sid := strings.TrimSpace(sessionID)
	rid := strings.TrimSpace(reqID)
	if tp == nil || tp.server == nil || sid == "" || rid == "" {
		return nil, false
	}
	tr := tp.server.TranslationConfigSnapshot()
	if !force {
		if outs, pk, _, ok := tp.lookupBatchToChinese(plan.UniqueTexts); ok {
			ov := plan.buildOverlay(outs, tr, pk)
			ov, contentHash := tp.mergeStoredRequestAnswers(sid, rid, plan.contentHash(pk), ov)
			tp.persistAndBroadcastRequestOverlay(sid, rid, contentHash, ov)
			return ov.Clone(), true
		}
	}

	flightKey := requestFlightKey(sid, rid)
	parentCtx, cancelFlight := context.WithCancel(context.Background())
	flight := &translationFlight{cancel: cancelFlight}
	tp.mu.Lock()
	if existing := tp.inFlight[flightKey]; existing != nil && !existing.canceled {
		tp.mu.Unlock()
		cancelFlight()
		return nil, false
	}
	tp.inFlight[flightKey] = flight
	tp.mu.Unlock()

	pendingID := agentproto.PendingRequestOverlayItemID(rid)
	answeredID := agentproto.AnsweredInputTurnItemID(rid)

	go func() {
		defer func() {
			cancelFlight()
			tp.mu.Lock()
			if tp.inFlight[flightKey] == flight {
				delete(tp.inFlight, flightKey)
			}
			tp.mu.Unlock()
		}()
		select {
		case tp.sem <- struct{}{}:
		case <-parentCtx.Done():
			return
		}
		defer func() { <-tp.sem }()

		ctx, cancel := context.WithTimeout(parentCtx, 180*time.Second)
		defer cancel()

		trSnap := tp.server.TranslationConfigSnapshot()
		backend := kongproto.ResolveTranslationBackend(tp.server.RedactedNodeConfig())

		translatingOv := agentproto.TurnItemOverlay{
			PluginID:    kongrpc.TranslationPluginID,
			Kind:        "request_translation",
			Status:      "translating",
			SourceLang:  trSnap.Plugin.TargetLang,
			TargetLang:  trSnap.Plugin.SourceLang,
			UpdatedAtMs: time.Now().UnixMilli(),
		}
		translatingOv, _ = tp.mergeStoredRequestAnswers(sid, rid, "", translatingOv)
		if tp.flightCanceled(flight) {
			return
		}
		tp.broadcastRequestOverlay(sid, rid, answeredID, translatingOv)

		outs, provKey, contentHash, err := tp.executeRequestBatch(ctx, backend.Enabled, plan, force)
		if tp.flightCanceled(flight) {
			return
		}
		if err != nil {
			tp.broadcastRequestOverlay(sid, rid, answeredID, agentproto.TurnItemOverlay{
				PluginID:    kongrpc.TranslationPluginID,
				Kind:        "request_translation",
				Status:      "error",
				Error:       err.Error(),
				UpdatedAtMs: time.Now().UnixMilli(),
			})
			return
		}
		ov := plan.buildOverlay(outs, trSnap, provKey)
		ov, finalHash := tp.mergeStoredRequestAnswers(sid, rid, contentHash, ov)
		tp.finishRequestFlight(flight, sid, rid, pendingID, answeredID, finalHash, ov)
	}()
	return nil, false
}

func (tp *translatePlugin) executeRequestBatch(
	ctx context.Context,
	localEnabled bool,
	plan requestTranslationPlan,
	force bool,
) (outs []string, provKey string, contentHash string, err error) {
	var lastErr error
	if localEnabled {
		outs, provKey, _, lErr := tp.translateBatchToChineseLocal(ctx, plan.UniqueTexts, force)
		if lErr == nil && len(outs) == len(plan.UniqueTexts) {
			return outs, provKey, plan.contentHash(provKey), nil
		}
		lastErr = lErr
	}
	if ctx.Err() == nil && tp.server.transports.peerHub != nil {
		segs := make([]translate.BatchSegment, len(plan.UniqueTexts))
		for i, u := range plan.UniqueTexts {
			segs[i] = translate.BatchSegment{Text: u}
		}
		peerRes, bErr := tp.invokeBorrow(ctx, kongrpc.MeshTranslateInvokeInput{
			Op:    "analyze_chinese",
			Text:  plan.UniqueTexts[0],
			Batch: segs,
			Force: force,
		})
		if bErr == nil && len(peerRes.BatchTranslated) == len(plan.UniqueTexts) {
			tp.storeBatchToChinese(plan.UniqueTexts, peerRes.BatchTranslated, peerRes.ProviderKey, peerRes.Model)
			return peerRes.BatchTranslated, peerRes.ProviderKey, plan.contentHash(peerRes.ProviderKey), nil
		}
		// Older mesh peers only handle single-text analyze_chinese; fall back segment by segment.
		if bErr == nil && len(plan.UniqueTexts) == 1 && strings.TrimSpace(peerRes.Translated) != "" {
			single := []string{peerRes.Translated}
			tp.storeBatchToChinese(plan.UniqueTexts, single, peerRes.ProviderKey, peerRes.Model)
			return single, peerRes.ProviderKey, plan.contentHash(peerRes.ProviderKey), nil
		}
		if bErr == nil && len(plan.UniqueTexts) > 1 {
			fallbackOuts := make([]string, len(plan.UniqueTexts))
			pk := peerRes.ProviderKey
			model := peerRes.Model
			allOK := true
			for i, u := range plan.UniqueTexts {
				if i == 0 && strings.TrimSpace(peerRes.Translated) != "" {
					fallbackOuts[0] = peerRes.Translated
					continue
				}
				itemRes, iErr := tp.invokeBorrow(ctx, kongrpc.MeshTranslateInvokeInput{
					Op:    "analyze_chinese",
					Text:  u,
					Force: force,
				})
				if iErr != nil || strings.TrimSpace(itemRes.Translated) == "" {
					allOK = false
					if lastErr == nil && iErr != nil {
						lastErr = iErr
					}
					break
				}
				fallbackOuts[i] = itemRes.Translated
				if pk == "" {
					pk = itemRes.ProviderKey
				}
				if model == "" {
					model = itemRes.Model
				}
			}
			if allOK {
				tp.storeBatchToChinese(plan.UniqueTexts, fallbackOuts, pk, model)
				return fallbackOuts, pk, plan.contentHash(pk), nil
			}
		} else if lastErr == nil && bErr != nil {
			lastErr = bErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no local or peer translation backend available")
	}
	return nil, "", "", lastErr
}

func (tp *translatePlugin) translateBatchToChineseLocal(
	ctx context.Context,
	texts []string,
	force bool,
) (outs []string, provKey, resolvedModel string, err error) {
	cl, base, configuredModel := tp.localClient("", "", "", "")
	resolvedModel, err = cl.ResolveModel(ctx)
	if err != nil {
		return nil, "", "", err
	}
	tp.cacheResolvedModel(base, configuredModel, resolvedModel)
	provKey = translate.ProviderKey(base, resolvedModel, false)
	if !force {
		if cachedOuts, pk, model, ok := tp.lookupBatchToChinese(texts); ok {
			if pk == "" {
				pk = provKey
			}
			if model == "" {
				model = resolvedModel
			}
			return cachedOuts, pk, model, nil
		}
	}
	outs, err = cl.TranslateBatchToChinese(ctx, texts)
	if err != nil {
		return nil, "", "", err
	}
	tp.storeBatchToChinese(texts, outs, provKey, resolvedModel)
	return outs, provKey, resolvedModel, nil
}

func answerOverlayContentHash(baseHash, sid, reqID string, ov agentproto.TurnItemOverlay) string {
	if len(ov.AnswerOriginals) == 0 && len(ov.AnswerTranslated) == 0 {
		return baseHash
	}
	h := sha256.New()
	h.Write([]byte(baseHash))
	h.Write([]byte{0})
	h.Write([]byte(sid))
	h.Write([]byte{0})
	h.Write([]byte(reqID))
	h.Write([]byte{0})
	for qid, origs := range ov.AnswerOriginals {
		h.Write([]byte(qid))
		for _, s := range origs {
			h.Write([]byte{0})
			h.Write([]byte(s))
		}
	}
	return "reqans_" + hex.EncodeToString(h.Sum(nil))
}

func (tp *translatePlugin) mergeStoredRequestAnswers(sid, reqID, baseHash string, ov agentproto.TurnItemOverlay) (agentproto.TurnItemOverlay, string) {
	if tp == nil || tp.server == nil || tp.server.overlays == nil {
		return ov, baseHash
	}
	existing, _, ok := tp.server.overlays.LookupSessionItemOverlay(
		kongrpc.TranslationPluginID,
		sid,
		agentproto.AnsweredInputTurnItemID(reqID),
		agentproto.PendingRequestOverlayItemID(reqID),
	)
	if !ok || (len(existing.AnswerOriginals) == 0 && len(existing.AnswerTranslated) == 0) {
		return ov, baseHash
	}
	ov.AnswerOriginals = make(map[string][]string, len(existing.AnswerOriginals))
	for k, v := range existing.AnswerOriginals {
		ov.AnswerOriginals[k] = append([]string(nil), v...)
	}
	ov.AnswerTranslated = make(map[string][]string, len(existing.AnswerTranslated))
	for k, v := range existing.AnswerTranslated {
		ov.AnswerTranslated[k] = append([]string(nil), v...)
	}
	return ov, answerOverlayContentHash(baseHash, sid, reqID, ov)
}

func (tp *translatePlugin) persistAndBroadcastRequestOverlay(sid, reqID, contentHash string, ov agentproto.TurnItemOverlay) {
	pendingID := agentproto.PendingRequestOverlayItemID(reqID)
	answeredID := agentproto.AnsweredInputTurnItemID(reqID)
	if tp.server.overlays != nil {
		_ = tp.server.overlays.PutForItems(kongrpc.TranslationPluginID, sid, []string{pendingID, answeredID}, contentHash, ov)
	}
	tp.broadcastRequestOverlay(sid, reqID, answeredID, ov)
}

func (tp *translatePlugin) finishRequestFlight(
	flight *translationFlight,
	sid, reqID, pendingID, answeredID, contentHash string,
	ov agentproto.TurnItemOverlay,
) bool {
	if tp == nil || flight == nil {
		return false
	}
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if flight.canceled {
		return false
	}
	if tp.server.overlays != nil {
		_ = tp.server.overlays.PutForItems(kongrpc.TranslationPluginID, sid, []string{pendingID, answeredID}, contentHash, ov)
	}
	tp.broadcastRequestOverlay(sid, reqID, answeredID, ov)
	return true
}

// BeforeRequestRespond translates non-secret custom Chinese "Other" answers into English before
// forwarding RequestDecision to the underlying agent driver, and attaches bilingual metadata to
// the request/answered-input overlay without mutating preset option labels.
func (tp *translatePlugin) BeforeRequestRespond(
	ctx context.Context,
	sessionID, requestID string,
	dec agentproto.RequestDecision,
) (agentproto.RequestDecision, error) {
	if tp == nil || tp.server == nil || tp.server.agent == nil || dec.SkipTranslation || len(dec.Answers) == 0 {
		return dec, nil
	}
	req, ok := tp.server.agent.LookupPendingRequest(sessionID, requestID)
	if !ok || req.Kind != agentproto.PendingRequestUserInput || len(req.Questions) == 0 {
		return dec, nil
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = strings.TrimSpace(sessionID)
	}
	if !tp.sessionTranslationEligible(sid) {
		return dec, nil
	}

	type answerTarget struct {
		qID      string
		valIdx   int
		orig     string
		question string
	}
	var targets []answerTarget
	for _, q := range req.Questions {
		if q.IsSecret {
			continue
		}
		vals := dec.Answers[q.ID]
		if len(vals) == 0 {
			continue
		}
		preset := make(map[string]bool, len(q.Options))
		for _, opt := range q.Options {
			preset[opt.Label] = true
		}
		for vi, raw := range vals {
			if preset[raw] || !translate.ShouldTranslateInput(raw) {
				continue
			}
			targets = append(targets, answerTarget{
				qID:      q.ID,
				valIdx:   vi,
				orig:     raw,
				question: strings.TrimSpace(q.Question),
			})
		}
	}
	if len(targets) == 0 {
		return dec, nil
	}

	tr := tp.server.TranslationConfigSnapshot()
	backend := kongproto.ResolveTranslationBackend(tp.server.RedactedNodeConfig())
	segs := make([]translate.BatchSegment, len(targets))
	var contextHintParts []string
	for i, tgt := range targets {
		segs[i] = translate.BatchSegment{Text: tgt.orig}
		if tgt.question != "" {
			contextHintParts = append(contextHintParts, tgt.question)
		}
	}
	contextHint := strings.Join(contextHintParts, "\n")
	translated, provKey, err := tp.translateSegmentsWithFallback(ctx, backend.Enabled, tr.Plugin.LearningEnabled, segs, contextHint)
	if err != nil {
		return dec, err
	}
	if len(translated) != len(targets) {
		return dec, errors.New("incomplete answer translation response")
	}

	nextDec := dec
	nextDec.Answers = make(map[string][]string, len(dec.Answers))
	for k, v := range dec.Answers {
		nextDec.Answers[k] = append([]string(nil), v...)
	}
	ansOriginals := make(map[string][]string)
	ansTranslated := make(map[string][]string)
	for i, tgt := range targets {
		en := strings.TrimSpace(translated[i])
		if en == "" {
			continue
		}
		nextDec.Answers[tgt.qID][tgt.valIdx] = en
		ansOriginals[tgt.qID] = append(ansOriginals[tgt.qID], tgt.orig)
		ansTranslated[tgt.qID] = append(ansTranslated[tgt.qID], en)
	}
	if len(ansTranslated) == 0 {
		return nextDec, nil
	}

	pendingID := agentproto.PendingRequestOverlayItemID(req.ID)
	answeredID := agentproto.AnsweredInputTurnItemID(req.ID)
	var ov agentproto.TurnItemOverlay
	baseHash := ""
	if tp.server.overlays != nil {
		if existing, h, found := tp.server.overlays.LookupSessionItemOverlay(kongrpc.TranslationPluginID, sid, answeredID, pendingID); found {
			ov = existing
			baseHash = h
		}
	}
	if ov.Kind == "" {
		ov = agentproto.TurnItemOverlay{
			PluginID:   kongrpc.TranslationPluginID,
			Kind:       "request_translation",
			Status:     "ready",
			SourceLang: tr.Plugin.SourceLang,
			TargetLang: tr.Plugin.TargetLang,
		}
	}
	if ov.ProviderKey == "" {
		ov.ProviderKey = provKey
	}
	ov.AnswerOriginals = ansOriginals
	ov.AnswerTranslated = ansTranslated
	ov.UpdatedAtMs = time.Now().UnixMilli()
	if baseHash == "" {
		baseHash = "reqans_" + overlayTextHash(sid+"\x00"+req.ID+"\x00"+provKey)
	} else {
		baseHash = answerOverlayContentHash(baseHash, sid, req.ID, ov)
	}
	tp.persistAndBroadcastRequestOverlay(sid, req.ID, baseHash, ov)
	return nextDec, nil
}
