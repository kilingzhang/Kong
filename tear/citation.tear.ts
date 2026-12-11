// Model test for the citation codec.
//
// Citations are encoded into markdown links so drafts, clipboard copies and
// sent messages keep the quote without a separate store. The model checks the
// pure codec invariants: a citation round-trips through FormatHref and
// ParseHref, Serialize is found again by Collect, ExpandForProvider and
// RestoreInPrompt round-trip the composer prompt, and Selector/FindRange
// return the exact rune range the user selected, including whitespace edges
// and unicode. File citations share the same link format, carry attachment
// metadata instead of a quote, and are rewritten when their path is uploaded.
import { assert, expect, g, generated, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const SOURCES = [
  "",
  "a",
  "abc",
  "a a a",
  "aa aa",
  " plain ",
  "two  spaces",
  "line1\nline2",
  "\ttab\there",
  "é漢…",
  "a\u00a0b",
  "a\u2003\u2003b",
  "x(y)z",
  "aaa",
];

const IDS = ["e1", "t1", "m1", "é", "x y", "0", "id"];
const TEXTS = [
  "hello",
  "hello world",
  "a\nb",
  "two  spaces",
  " padded ",
  "é…",
  "[brackets](x)",
  "50%",
  "a+b",
  "\\slash",
  "<tag>",
  "(paren)",
  "a b",
];
const COMMENTS: (string | null)[] = [null, "", "note", " multi\nline "];
const CONTEXT = ["", "ctx ", "  spaced  ", "é", "a\nb"];

const UPLOADED_TO = "/uploaded/remote.bin";

interface FilePreset {
  path: string;
  startLine: number;
  endLine: number;
  text: string;
  comment: string | null;
  env: string;
  diff: boolean;
  mediaKind: string;
  mediaUrl: string;
  fileId: string;
  name: string;
  detail: string;
  durationMs: number;
  mimeType: string;
}

const FILES: FilePreset[] = [
  {
    path: "/repo/a.go",
    startLine: 3,
    endLine: 9,
    text: "func main()",
    comment: null,
    env: "",
    diff: false,
    mediaKind: "",
    mediaUrl: "",
    fileId: "",
    name: "",
    detail: "",
    durationMs: 0,
    mimeType: "",
  },
  {
    path: "src/b.ts",
    startLine: 0,
    endLine: 0,
    text: "",
    comment: null,
    env: "",
    diff: false,
    mediaKind: "",
    mediaUrl: "",
    fileId: "",
    name: "",
    detail: "",
    durationMs: 0,
    mimeType: "",
  },
  {
    path: "folder/",
    startLine: 0,
    endLine: 0,
    text: "",
    comment: "look",
    env: "",
    diff: false,
    mediaKind: "",
    mediaUrl: "",
    fileId: "",
    name: "",
    detail: "",
    durationMs: 0,
    mimeType: "",
  },
  {
    path: "/tmp/x y.txt",
    startLine: 1,
    endLine: 1,
    text: "a\nb",
    comment: "",
    env: "e1",
    diff: true,
    mediaKind: "",
    mediaUrl: "",
    fileId: "",
    name: "",
    detail: "",
    durationMs: 0,
    mimeType: "",
  },
  {
    path: "",
    startLine: 0,
    endLine: 0,
    text: "",
    comment: null,
    env: "",
    diff: false,
    mediaKind: "image",
    mediaUrl: "https://x/y.png",
    fileId: "",
    name: "",
    detail: "",
    durationMs: 0,
    mimeType: "image/png",
  },
  {
    path: "",
    startLine: 0,
    endLine: 0,
    text: "clip",
    comment: null,
    env: "",
    diff: false,
    mediaKind: "video",
    mediaUrl: "",
    fileId: "f1",
    name: "clip",
    detail: "d",
    durationMs: 1234,
    mimeType: "video/mp4",
  },
  {
    path: "/repo/c.go",
    startLine: 5,
    endLine: 5,
    text: "x",
    comment: null,
    env: "",
    diff: false,
    mediaKind: "",
    mediaUrl: "",
    fileId: "",
    name: "c.go",
    detail: "",
    durationMs: 0,
    mimeType: "",
  },
  {
    path: "é/漢.go",
    startLine: 0,
    endLine: 0,
    text: "unicode",
    comment: null,
    env: "",
    diff: false,
    mediaKind: "",
    mediaUrl: "",
    fileId: "",
    name: "",
    detail: "",
    durationMs: 0,
    mimeType: "",
  },
];

const DISPLAY_PREFIXES = ["alpha", "alpha\n\n\nbeta", " spaced ", ""];
const DISPLAY_SUFFIXES = ["omega", "", "\n\n\ntail"];
// Fixed links whose labels and wire form are known without calling the bridge.
const QUOTE_LINK =
  "[Assistant quote](kong-citation://v1/e1/t1/m1?text=quoted+text&start=0&end=11&prefix=&suffix=)";
const BAD_LINK =
  "[Assistant quote](kong-citation://v1/e1/t1?text=x&start=0&end=1&prefix=&suffix=)";
const FILE_LINK =
  "[Attached file](kong-citation://v1/file?end_line=9&line=3&path=%2Frepo%2Fa.go&text=x)";
const REF_OK =
  '<session_reference>{"session_id":"s1","agent_type":"claude","server_id":"srv","title":"RefTitle"}</session_reference>';
const REF_BAD =
  '<session_reference>{"session_id":"s1","title":"BadTitle"}</session_reference>';
const REF_TRUNC =
  '<session_reference>{"session_id":"s1","agent_type":"claude","server_id":"srv","title":"TruncTitle"}';
const BLOCK_MARKER = "[assistant-quote-1]";
const BLOCK =
  '\n\n<assistant_citations>\ndescription\n[{"id":"assistant-quote-1","citation":{"version":1,"environmentId":"e1","threadId":"t1","messageId":"m1","text":"quoted text","start":0,"end":11,"prefix":"","suffix":""}}]\n</assistant_citations>';

function buildDisplayPrompt(a: Act): string {
  const prefix = DISPLAY_PREFIXES[a.displayPrefixIdx % DISPLAY_PREFIXES.length]!;
  const suffix = DISPLAY_SUFFIXES[a.displaySuffixIdx % DISPLAY_SUFFIXES.length]!;
  const link = a.linkKind === 1 ? QUOTE_LINK : a.linkKind === 2 ? BAD_LINK : a.linkKind === 3 ? FILE_LINK : "";
  const ref = a.refKind === 1 ? REF_OK : a.refKind === 2 ? REF_BAD : a.refKind === 3 ? REF_TRUNC : "";
  const middle = a.blockKind === 1 ? BLOCK_MARKER : "";
  const block = a.blockKind === 1 ? BLOCK : "";
  return prefix + link + middle + ref + suffix + block;
}

type Op = "selector" | "citation" | "text";

interface Act {
  op: Op;
  sourceIdx: number;
  start: number;
  end: number;
  corrupt: boolean;
  corruptKind: number;
  file: boolean;
  fileIdx: number;
  fileCorrupt: number;
  mapHit: boolean;
  envIdx: number;
  threadIdx: number;
  msgIdx: number;
  textIdx: number;
  commentIdx: number;
  prefixIdx: number;
  suffixIdx: number;
  startLine: number;
  span: number;
  displayPrefixIdx: number;
  displaySuffixIdx: number;
  linkKind: number;
  refKind: number;
  blockKind: number;
}

interface Cit {
  version: number;
  environmentId: string;
  threadId: string;
  messageId: string;
  text: string;
  comment: string | null;
  start: number;
  end: number;
  prefix: string;
  suffix: string;
  path: string;
  startLine: number;
  endLine: number;
  diff: boolean;
  mediaKind: string;
  mediaUrl: string;
  fileId: string;
  name: string;
  detail: string;
  durationMs: number;
  mimeType: string;
}

interface Pending {
  kind: Op;
  source: string;
  start: number;
  end: number;
  runeLen: number;
  expectedSelectorOK: boolean;
  citation: Cit;
  mapHit: boolean;
  prompt: string;
  prefix: string;
  suffix: string;
  linkKind: number;
  refKind: number;
  blockKind: number;
}

interface RawCit {
  version?: number;
  environmentId?: string;
  threadId?: string;
  messageId?: string;
  text?: string;
  comment?: string | null;
  start?: number;
  end?: number;
  prefix?: string;
  suffix?: string;
  path?: string;
  startLine?: number;
  endLine?: number;
  fromDiff?: boolean;
  diff?: boolean;
  mediaKind?: string;
  mediaUrl?: string;
  fileId?: string;
  name?: string;
  detail?: string;
  durationMs?: number;
  mimeType?: string;
}

interface Entry {
  id?: string;
  citation?: RawCit;
}

interface Reply {
  valid?: boolean;
  href?: string;
  parsed?: RawCit;
  parsedOK?: boolean;
  serialized?: string;
  collectCount?: number;
  collected?: RawCit[];
  label?: string;
  linkLabel?: string;
  candidateCount?: number;
  firstCandidate?: RawCit;
  selectorOK?: boolean;
  selectorCitation?: RawCit;
  findOK?: boolean;
  findStart?: number;
  findEnd?: number;
  findNormalized?: string;
  quoteNormalized?: string;
  occurrences?: number;
  sourceNormalized?: string;
  boundaries?: number[];
  expanded?: string;
  splitOK?: boolean;
  splitBody?: string;
  splitEntries?: Entry[];
  restored?: string;
  readable?: string;
  readable2?: string;
  readableCount?: number;
  rewriteInline?: string;
  rewriteInlineOK?: boolean;
  rewriteInlinePath?: string;
  rewriteExpanded?: string;
  rewriteSplitOK?: boolean;
  rewritePath?: string;
  display?: string;
  plain?: string;
  rendered?: string;
  readableCollectCount?: number;
  displayHasHref?: boolean;
  displayHasSessionOpen?: boolean;
  displayHasSessionClose?: boolean;
  displayHasCitationsOpen?: boolean;
  plainHasHref?: boolean;
  renderedHasHref?: boolean;
  sessionOpen?: string;
  sessionClose?: string;
  citationsOpen?: string;
  hrefPrefix?: string;
  error?: string;
}

interface State {
  pending: Pending | null;
}

const citationHost = host<BridgeProc, Act, Record<string, never>, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "citation"),
  act: (app, action) => app.request(action.op, action),
  observe: async () => ({}),
  close: (app) => app.close(),
});

function runes(s: string): string[] {
  return Array.from(s);
}

function isBlank(s: string): boolean {
  return /^[ \t\n\r\u00a0\u2003]*$/.test(s);
}

// normalizeJs mirrors NormalizeText: every whitespace run becomes one space.
function normalizeJs(s: string): string {
  return s.replace(/[ \t\n\r\u00a0\u2003]+/g, " ");
}

// scanOccurrences mirrors FindRange's overlapping scan: after a match the
// search resumes one rune later.
function scanOccurrences(s: string, q: string): number {
  if (q === "") return 0;
  let count = 0;
  let from = 0;
  for (;;) {
    const at = s.indexOf(q, from);
    if (at < 0) return count;
    count++;
    from = at + 1;
  }
}

function normCit(raw: RawCit | undefined | null): Cit | null {
  if (raw === null || raw === undefined) return null;
  return {
    version: raw.version ?? 0,
    environmentId: raw.environmentId ?? "",
    threadId: raw.threadId ?? "",
    messageId: raw.messageId ?? "",
    text: raw.text ?? "",
    comment: raw.comment ?? null,
    start: raw.start ?? 0,
    end: raw.end ?? 0,
    prefix: raw.prefix ?? "",
    suffix: raw.suffix ?? "",
    path: raw.path ?? "",
    startLine: raw.startLine ?? 0,
    endLine: raw.endLine ?? 0,
    diff: raw.fromDiff ?? raw.diff ?? false,
    mediaKind: raw.mediaKind ?? "",
    mediaUrl: raw.mediaUrl ?? "",
    fileId: raw.fileId ?? "",
    name: raw.name ?? "",
    detail: raw.detail ?? "",
    durationMs: raw.durationMs ?? 0,
    mimeType: raw.mimeType ?? "",
  };
}

function isFileCit(cit: Cit): boolean {
  return cit.path !== "" || cit.mediaKind !== "" || cit.mediaUrl !== "" || cit.fileId !== "";
}

function idValid(s: string): boolean {
  return s !== "" && s.trim() === s && runes(s).length <= 4096;
}

function quoteValid(cit: Cit): boolean {
  return (
    cit.version === 1 &&
    idValid(cit.environmentId) &&
    idValid(cit.threadId) &&
    idValid(cit.messageId) &&
    cit.text.trim() !== "" &&
    runes(cit.text).length <= 8000 &&
    cit.start >= 0 &&
    cit.end > cit.start &&
    runes(cit.prefix).length <= 32 &&
    runes(cit.suffix).length <= 32 &&
    (cit.comment === null || runes(cit.comment).length <= 8000)
  );
}

function fileValid(cit: Cit): boolean {
  const hasTarget =
    cit.path.trim() !== "" ||
    (cit.mediaKind.trim() !== "" && (cit.mediaUrl.trim() !== "" || cit.fileId.trim() !== ""));
  if (cit.version !== 1 || !hasTarget || runes(cit.path).length > 4096) return false;
  if (runes(cit.mediaUrl).length > 4096 || runes(cit.fileId).length > 4096) return false;
  if (runes(cit.name).length > 4096) return false;
  if (cit.durationMs < 0) return false;
  if (cit.environmentId !== "" && !idValid(cit.environmentId)) return false;
  if (runes(cit.text).length > 8000) return false;
  if (cit.comment !== null && runes(cit.comment).length > 8000) return false;
  if (cit.startLine === 0) return cit.endLine === 0;
  return cit.startLine > 0 && cit.endLine >= cit.startLine;
}

function isValid(cit: Cit): boolean {
  return isFileCit(cit) ? fileValid(cit) : quoteValid(cit);
}

// wireForm is the citation FormatHref can represent: the protocol version
// lives in the href scheme, and file line/duration values outside the encoded
// range are dropped by the writer while a parse of the link stays valid.
function wireForm(cit: Cit): Cit {
  const wire: Cit = { ...cit, version: 1 };
  if (isFileCit(cit)) {
    if (wire.startLine <= 0) {
      wire.startLine = 0;
      wire.endLine = 0;
    }
    if (wire.durationMs < 0) wire.durationMs = 0;
  }
  return wire;
}

function buildCitation(a: Act): Cit {
  let cit: Cit = {
    version: 1,
    environmentId: IDS[a.envIdx % IDS.length]!,
    threadId: IDS[a.threadIdx % IDS.length]!,
    messageId: IDS[a.msgIdx % IDS.length]!,
    text: TEXTS[a.textIdx % TEXTS.length]!,
    comment: COMMENTS[a.commentIdx % COMMENTS.length]!,
    start: a.startLine,
    end: a.startLine + Math.max(1, a.span),
    prefix: CONTEXT[a.prefixIdx % CONTEXT.length]!,
    suffix: CONTEXT[a.suffixIdx % CONTEXT.length]!,
    path: "",
    startLine: 0,
    endLine: 0,
    diff: false,
    mediaKind: "",
    mediaUrl: "",
    fileId: "",
    name: "",
    detail: "",
    durationMs: 0,
    mimeType: "",
  };
  if (a.file) {
    const f = FILES[a.fileIdx % FILES.length]!;
    cit = {
      ...cit,
      environmentId: f.env,
      threadId: "",
      messageId: "",
      text: f.text,
      comment: f.comment,
      start: 0,
      end: 0,
      prefix: "",
      suffix: "",
      path: f.path,
      startLine: f.startLine,
      endLine: f.endLine,
      diff: f.diff,
      mediaKind: f.mediaKind,
      mediaUrl: f.mediaUrl,
      fileId: f.fileId,
      name: f.name,
      detail: f.detail,
      durationMs: f.durationMs,
      mimeType: f.mimeType,
    };
    if (!a.corrupt) return cit;
    switch (a.fileCorrupt % 8) {
      case 0:
        cit.version = 0;
        break;
      case 1:
        cit.durationMs = -1;
        break;
      case 2:
        cit.startLine = 0;
        cit.endLine = 5;
        break;
      case 3:
        cit.startLine = 5;
        cit.endLine = 3;
        break;
      case 4:
        cit.path = "x".repeat(4097);
        break;
      case 5:
        cit.path = "";
        cit.mediaKind = "";
        cit.mediaUrl = "";
        cit.fileId = "";
        break;
      case 6:
        cit.environmentId = " ";
        break;
      default:
        cit.comment = "x".repeat(8001);
        break;
    }
    return cit;
  }
  if (!a.corrupt) return cit;
  switch (a.corruptKind % 8) {
    case 0:
      cit.version = 0;
      break;
    case 1:
      cit.environmentId = " ";
      break;
    case 2:
      cit.text = "   ";
      break;
    case 3:
      cit.start = -1;
      break;
    case 4:
      cit.end = cit.start;
      break;
    case 5:
      cit.prefix = "x".repeat(33);
      break;
    case 6:
      cit.comment = "x".repeat(8001);
      break;
    default:
      cit.messageId = "";
      break;
  }
  return cit;
}

export default test<Act, State, { citation: typeof citationHost }>({
  id: "citation-codec",
  maxSteps: 40,
  hosts: { citation: citationHost },
  state: () => ({ pending: null }),
  choices(): Choice<Act>[] {
    const base = {
      sourceIdx: g.constant(0),
      start: g.constant(0),
      end: g.constant(0),
      corrupt: g.constant(false),
      corruptKind: g.constant(0),
      file: g.constant(false),
      fileIdx: g.constant(0),
      fileCorrupt: g.constant(0),
      mapHit: g.constant(false),
      envIdx: g.constant(0),
      threadIdx: g.constant(0),
      msgIdx: g.constant(0),
      textIdx: g.constant(0),
      commentIdx: g.constant(0),
      prefixIdx: g.constant(0),
      suffixIdx: g.constant(0),
      startLine: g.constant(0),
      span: g.constant(1),
      displayPrefixIdx: g.constant(0),
      displaySuffixIdx: g.constant(0),
      linkKind: g.constant(0),
      refKind: g.constant(0),
      blockKind: g.constant(0),
    };
    return [
      generated<Act>(
        "selector",
        g.object({
          ...base,
          op: g.constant("selector"),
          sourceIdx: g.int(0, SOURCES.length - 1),
          start: g.int(0, 12),
          end: g.int(0, 12),
        }),
        6,
      ),
      generated<Act>(
        "citation-valid",
        g.object({
          ...base,
          op: g.constant("citation"),
          corrupt: g.constant(false),
          envIdx: g.int(0, IDS.length - 1),
          threadIdx: g.int(0, IDS.length - 1),
          msgIdx: g.int(0, IDS.length - 1),
          textIdx: g.int(0, TEXTS.length - 1),
          commentIdx: g.int(0, COMMENTS.length - 1),
          prefixIdx: g.int(0, CONTEXT.length - 1),
          suffixIdx: g.int(0, CONTEXT.length - 1),
          startLine: g.int(0, 10),
          span: g.int(1, 10),
          mapHit: g.bool(),
        }),
        6,
      ),
      generated<Act>(
        "citation-invalid",
        g.object({
          ...base,
          op: g.constant("citation"),
          corrupt: g.constant(true),
          corruptKind: g.int(0, 7),
          envIdx: g.int(0, IDS.length - 1),
          threadIdx: g.int(0, IDS.length - 1),
          msgIdx: g.int(0, IDS.length - 1),
          textIdx: g.int(0, TEXTS.length - 1),
          commentIdx: g.int(0, COMMENTS.length - 1),
          prefixIdx: g.int(0, CONTEXT.length - 1),
          suffixIdx: g.int(0, CONTEXT.length - 1),
          startLine: g.int(0, 10),
          span: g.int(1, 10),
        }),
        2,
      ),
      generated<Act>(
        "citation-file-valid",
        g.object({
          ...base,
          op: g.constant("citation"),
          corrupt: g.constant(false),
          file: g.constant(true),
          fileIdx: g.int(0, FILES.length - 1),
          mapHit: g.bool(),
        }),
        6,
      ),
      generated<Act>(
        "citation-file-invalid",
        g.object({
          ...base,
          op: g.constant("citation"),
          corrupt: g.constant(true),
          file: g.constant(true),
          fileIdx: g.int(0, FILES.length - 1),
          fileCorrupt: g.int(0, 7),
          mapHit: g.bool(),
        }),
        2,
      ),
      generated<Act>(
        "display",
        g.object({
          ...base,
          op: g.constant("text"),
          displayPrefixIdx: g.int(0, DISPLAY_PREFIXES.length - 1),
          displaySuffixIdx: g.int(0, DISPLAY_SUFFIXES.length - 1),
          linkKind: g.int(0, 3),
          refKind: g.int(0, 3),
          blockKind: g.int(0, 1),
        }),
        6,
      ),
    ];
  },
  act(w, action) {
    const st = w.state;
    const app = w.hosts.citation;
    if (action.op === "text") {
      const prompt = buildDisplayPrompt(action);
      st.pending = {
        kind: "text",
        source: prompt,
        start: 0,
        end: 0,
        runeLen: 0,
        expectedSelectorOK: false,
        citation: buildCitation(action),
        mapHit: false,
        prompt,
        prefix: DISPLAY_PREFIXES[action.displayPrefixIdx % DISPLAY_PREFIXES.length]!,
        suffix: DISPLAY_SUFFIXES[action.displaySuffixIdx % DISPLAY_SUFFIXES.length]!,
        linkKind: action.linkKind,
        refKind: action.refKind,
        blockKind: action.blockKind,
      };
      app.send({ op: "text", prompt });
      return;
    }
    if (action.op === "selector") {
      const source = SOURCES[action.sourceIdx % SOURCES.length]!;
      const parts = runes(source);
      const ok =
        action.start >= 0 &&
        action.start < action.end &&
        action.end <= parts.length &&
        !isBlank(parts.slice(action.start, action.end).join(""));
      st.pending = {
        kind: "selector",
        source,
        start: action.start,
        end: action.end,
        runeLen: parts.length,
        expectedSelectorOK: ok,
        citation: buildCitation(action),
        mapHit: false,
        prompt: "",
        prefix: "",
        suffix: "",
        linkKind: 0,
        refKind: 0,
        blockKind: 0,
      };
      app.send({ op: "selector", source, start: action.start, end: action.end });
      return;
    }
    const cit = buildCitation(action);
    st.pending = {
      kind: "citation",
      source: "",
      start: 0,
      end: 0,
      runeLen: 0,
      expectedSelectorOK: false,
      citation: cit,
      mapHit: action.mapHit,
      prompt: "",
      prefix: "",
      suffix: "",
      linkKind: 0,
      refKind: 0,
      blockKind: 0,
    };
    const uploaded: Record<string, string> =
      action.mapHit && isFileCit(cit) && cit.path.trim() !== ""
        ? { [cit.path.trim()]: UPLOADED_TO }
        : { "/not/the/path": UPLOADED_TO };
    // The Go wire type names the diff flag fromDiff; the model keeps the short
    // name locally and maps it on the way out.
    app.send({ op: "citation", citation: { ...cit, fromDiff: cit.diff }, uploaded });
  },
  reply(w, _sent, raw) {
    const r = raw as Reply;
    const st = w.state;
    const p = st.pending;
    if (p === null) return;
    assert(!r.error, "op-error", `${p.kind}: ${r.error ?? ""}`);
    if (p.kind === "selector") {
      expect(!!r.selectorOK, "selector-ok").toEqual(p.expectedSelectorOK);
      if (p.expectedSelectorOK) {
        const quote = runes(p.source).slice(p.start, p.end).join("");
        expect(normCit(r.selectorCitation)?.text ?? "", "selector-text").toEqual(quote);
        const boundaries = r.boundaries ?? [];
        const sourceNormalized = normalizeJs(p.source);
        // Boundaries map normalized rune offsets back to source rune offsets,
        // so there is one per normalized rune plus the end offset.
        expect(boundaries.length, "boundary-len").toEqual(runes(sourceNormalized).length + 1);
        if (boundaries.length === runes(sourceNormalized).length + 1) {
          expect(boundaries[0], "boundary-first").toEqual(0);
          expect(boundaries[boundaries.length - 1], "boundary-last").toEqual(p.runeLen);
          for (let i = 1; i < boundaries.length; i++) {
            assert(boundaries[i]! > boundaries[i - 1]!, "boundary-order", `boundaries not increasing at ${i}`);
          }
        }
        expect(r.sourceNormalized ?? "", "source-normalized").toEqual(sourceNormalized);
        const quoteNormalized = normalizeJs(quote);
        expect(r.quoteNormalized ?? "", "quote-normalized").toEqual(quoteNormalized);
        const occurrences = scanOccurrences(sourceNormalized, quoteNormalized);
        const findOK = !!r.findOK;
        if (findOK) {
          expect(r.findNormalized ?? "", "find-normalized").toEqual(quoteNormalized);
        }
        if (occurrences === 1) {
          expect(findOK, "find-unique").toEqual(true);
          expect(r.findStart ?? -1, "find-start").toEqual(p.start);
          expect(r.findEnd ?? -1, "find-end").toEqual(p.end);
        }
      }
      st.pending = null;
      return;
    }
    if (p.kind === "text") {
      const prompt = p.prompt;
      const collect = r.collectCount ?? 0;
      const expectedCollect = p.linkKind === 1 || p.linkKind === 3 ? 1 : 0;
      expect(collect, "text-collect-count").toEqual(expectedCollect);
      const display = r.display ?? "";
      expect(!!r.displayHasSessionOpen, "display-session-open").toEqual(false);
      expect(!!r.displayHasSessionClose, "display-session-close").toEqual(false);
      expect(!!r.displayHasCitationsOpen, "display-citations-open").toEqual(false);
      // A malformed link is not collected, so the display keeps its raw href;
      // every collected link and restored block must disappear from display.
      if (p.linkKind !== 2) {
        expect(!!r.displayHasHref, "display-no-href").toEqual(false);
      }
      if (p.linkKind === 0 && p.refKind === 0 && p.blockKind === 0) {
        expect(display, "display-plain-text").toEqual(
          (p.prefix + p.suffix).trim().replace(/\n{3,}/g, "\n\n"),
        );
      }
      const prefixWord = p.prefix.trim().split(/\s+/)[0] ?? "";
      if (prefixWord !== "") {
        assert(display.includes(prefixWord), "display-keeps-prefix", `${prompt}: ${display}`);
      }
      if (p.refKind === 1) {
        assert(display.includes("RefTitle"), "display-session-title", display);
      } else if (p.refKind === 2) {
        assert(!display.includes("BadTitle"), "display-drops-malformed-ref", display);
      } else if (p.refKind === 3) {
        assert(!display.includes("TruncTitle"), "display-drops-truncated-ref", display);
        // The truncated reference swallows everything after its open tag.
        const suffixWord = p.suffix.trim().split(/\s+/)[0] ?? "";
        if (suffixWord !== "") {
          assert(!display.includes(suffixWord), "display-truncates-tail", display);
        }
      }
      if (p.blockKind === 1) {
        assert(display.includes("quoted text"), "display-restored-block", display);
        assert(!display.includes("description"), "display-drops-block-body", display);
      }
      if (p.linkKind === 1) {
        assert(display.includes("quoted text"), "display-quote-label", display);
        assert(!display.includes("Assistant quote"), "display-no-placeholder", display);
      }
      if (p.linkKind === 3) {
        assert(display.includes("a.go:3-9"), "display-file-label", display);
      }

      if (collect === 0) {
        expect(r.plain ?? "", "plain-identity").toEqual(prompt);
        expect(r.rendered ?? "", "rendered-identity").toEqual(prompt);
      } else {
        expect(!!r.plainHasHref, "plain-no-href").toEqual(false);
        if (p.linkKind === 1) {
          assert((r.plain ?? "").includes("quoted text"), "plain-quote-text", r.plain ?? "");
          assert((r.rendered ?? "").includes("> Assistant quote:"), "rendered-quote", r.rendered ?? "");
        } else {
          assert((r.plain ?? "").includes("/repo/a.go:3-9"), "plain-file-location", r.plain ?? "");
          assert((r.rendered ?? "").includes("> Attached file:"), "rendered-file", r.rendered ?? "");
        }
      }
      expect(r.readableCollectCount ?? -1, "readable-collect-count").toEqual(collect);
      expect(r.readable2 ?? "", "readable-idempotent-text").toEqual(r.readable ?? "");
      st.pending = null;
      return;
    }

    const cit = p.citation;
    const file = isFileCit(cit);
    const wire = wireForm(cit);
    expect(!!r.valid, "valid").toEqual(isValid(cit));
    // The protocol version lives in the href scheme, so FormatHref normalizes
    // any in-memory version to v1; the remaining fields must survive the
    // round-trip, except values the file writer cannot encode.
    expect(!!r.parsedOK, "parsed-ok").toEqual(isValid(wire));
    const linkLabel = file ? "Attached file" : "Assistant quote";
    expect(r.serialized ?? "", "serialized").toEqual(`[${linkLabel}](${r.href ?? ""})`);
    assert(
      (r.href ?? "").startsWith("kong-citation://v1/"),
      "href-prefix",
      `unexpected href ${r.href ?? ""}`,
    );

    if (r.parsedOK) {
      expect(normCit(r.parsed), "parsed-equal").toEqual(wire);
      expect(r.collectCount ?? 0, "collect-count").toEqual(1);
      expect(normCit((r.collected ?? [])[0]), "collect-equal").toEqual(wire);
      assert((r.candidateCount ?? 0) >= 1, "candidate-count", "no reveal candidates");
      expect(normCit(r.firstCandidate), "candidate-first").toEqual(cit);
      expect(!!r.splitOK, "split-ok").toEqual(true);
      const entries = r.splitEntries ?? [];
      expect(entries.length, "split-entry-count").toEqual(1);
      expect(entries[0]?.id ?? "", "split-entry-id").toEqual(
        isFileCit(wire) ? "attached-file-1" : "assistant-quote-1",
      );
      expect(r.splitBody ?? "", "split-body").toEqual(`prompt [${entries[0]?.id ?? ""}]`);
      expect(normCit(entries[0]?.citation), "split-entry-citation").toEqual(wire);
      expect(r.restored ?? "", "restored").toEqual(`prompt ${r.serialized ?? ""}`);
      expect(r.readableCount ?? 0, "readable-count").toEqual(1);
      expect(r.readable2 ?? "", "readable-idempotent").toEqual(r.readable ?? "");
    } else {
      expect(r.collectCount ?? 0, "invalid-collect").toEqual(0);
      expect(!!r.splitOK, "invalid-split").toEqual(false);
      expect(r.restored ?? "", "invalid-restored").toEqual(r.expanded ?? "");
      expect(r.readableCount ?? 0, "invalid-readable").toEqual(0);
    }

    // Rewriting works on the serialized link, so a citation that only becomes
    // valid after FormatHref normalization is rewritten like any other file.
    const rewrittenHit = file && isValid(wire) && p.mapHit && cit.path.trim() !== "";
    if (rewrittenHit) {
      expect(!!r.rewriteInlineOK, "rewrite-inline-ok").toEqual(true);
      expect(r.rewriteInlinePath ?? "", "rewrite-inline-path").toEqual(UPLOADED_TO);
      expect(!!r.rewriteSplitOK, "rewrite-split-ok").toEqual(true);
      expect(r.rewritePath ?? "", "rewrite-path").toEqual(UPLOADED_TO);
    } else {
      expect(r.rewriteInline ?? "", "rewrite-inline-unchanged").toEqual(`see ${r.serialized ?? ""}`);
      expect(r.rewriteExpanded ?? "", "rewrite-expanded-unchanged").toEqual(r.expanded ?? "");
    }
    st.pending = null;
  },
  check() {},
});
