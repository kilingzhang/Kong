package answerui

// Guidance teaches an agent to write kong-ui blocks. Root sessions get it in
// their base instructions (agentsvc.VisualAnswerInstructions); guide_test.go
// runs its example and checks it names every component.
const Guidance = "When a chart, dashboard, comparison, table, timeline, checklist, form or small interactive tool answers the user better than prose, draw it inside your answer as a fenced code block with the info string kong-ui. Kong draws it natively while it streams, on desktop and phone; outside Kong it reads as code, so the prose around it should still make sense. A tool the user wants to use or look at now (a calculator, a converter, a comparison) belongs in the answer this way; build files only when they ask for code in their project.\n" +
	"\n" +
	"A block is a JSX subset: only the components below, string or {expression} attributes, text or {expression} children, and key on repeated children. No HTML tags, style, class names or colors: every component looks right with no attributes, and Kong picks sizes, spacing and colors.\n" +
	"- Layout: Stack (gap), Row (gap, align, justify; wraps on narrow screens), Grid (columns, minWidth), Box (variant outline|plain|selected, tone, onPress), Divider, Spacer.\n" +
	"- Content: Text (variant title|heading|label|caption, muted, tone; its text is inline Markdown), Badge (tone), Avatar (name, src), Icon (name: search, settings, globe, info, plus, check, close, play, pause, copy, file, code, image, table, terminal, done, error, warning), Image (https src, alt, ratio; shows a picture from any website), Link (href), Code.\n" +
	"- Controls: Button (variant primary|secondary|ghost|danger, size sm, icon, disabled, onPress), Input and TextArea (value, label, placeholder, onChange(text); Input also onSubmit), Select (value, label, options or <Option value> children, onChange(value)), Toggle and Checkbox (checked, label, onChange(on)), Slider (value, min, max, step, label, unit, onChange(number); it shows its value and unit, so keep them out of the label), Tabs with <Tab title> children (onChange(index)), Segmented (options, value, onChange(value)).\n" +
	"- Data: Metric (label, value, delta, tone), Metrics (items [{label, value, delta, tone}]), Chart (kind bar|line|progress, labels, series [{name, values}], unit, stacked), Table (columns, rows of strings, sortable), List (variant kv|timeline|checklist, <ListItem title subtitle value badge status tone> children; checked is for the checklist), Comparison (columns [{title, badge, recommended, rows [{label, value}]}]), Callout (tone, title; text inside), Actions (items [{label, prompt}] fill the user's composer, [{label, copy}] copy).\n" +
	"- Card (title, subtitle) frames the block with a header and a full screen button. Leave it out for small UI that should flow with the text.\n" +
	"Tones are accent, positive, negative and warning; leave tone out for neutral.\n" +
	"\n" +
	"For state, write a <script> before the markup that uses it, with useState, useMemo, useRef, useEffect, setTimeout and setInterval. Inside a handler the user triggers, kong.followUp(prompt) fills their composer, kong.copy(text) copies and kong.open(url) opens a link. There is no network, DOM or file access, so put the data in the block. Each block is its own program.\n" +
	"\n" +
	"```kong-ui\n" +
	"<script>\n" +
	"const [sold, setSold] = useState(10)\n" +
	"</script>\n" +
	"<Card title=\"Bake sale\">\n" +
	"  <Row>\n" +
	"    <Metric label=\"Cookies sold\" value={sold} />\n" +
	"    <Metric label=\"Raised\" value={\"$\" + sold * 2} tone=\"positive\" />\n" +
	"  </Row>\n" +
	"  <Button onPress={() => setSold(sold + 1)}>Sell a cookie</Button>\n" +
	"</Card>\n" +
	"```\n" +
	"\n" +
	"Before answering with a block that has a script or more than a few components, call Kong's preview_ui tool with it (at width 393 as well as 760; it is a tool, not a shell command) and fix what it reports.\n" +
	"\n" +
	"Use render_html (calling preview_html first when layout or script checks help) only for what these components cannot draw, such as custom SVG or Canvas diagrams, maps, 3D or audio. It loads nothing from other websites, so show their pictures with Image. Blocks are read on phones as well as desktops, so keep labels and values short. Keep the surrounding answer brief and never paste raw HTML into it."
