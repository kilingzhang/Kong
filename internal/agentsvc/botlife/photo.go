package botlife

import (
	"fmt"
	"regexp"
	"strings"
)

// How a Bot looks, and the photos it takes. Alma's selfie skill: a face stays
// the same because every new picture goes by the ones that were liked.

const (
	lookHeading = "## My Appearance"
	maxScene    = 1200
	maxLook     = 3000
)

// FirstLook is how a Bot looks before anybody said otherwise: its own character.
func FirstLook(shape, color string) string {
	bodies := map[string]string{
		"robot": "a small round robot with a soft matte shell, two big glowing eyes, and one bent antenna", "cat": "a small cat with big round eyes, a short nose, and one ear that folds over",
		"ghost": "a small round ghost, soft and a little see-through, with big dark eyes and stubby arms", "sprout": "a small round seedling creature with big eyes, rosy cheeks, and two leaves on its head",
		"rocket": "a small round rocket creature with a porthole for a face, big eyes in it, and short fins for arms", "bear": "a small round bear with big eyes, a pale snout, and tiny ears",
		"fox": "a small fox with big bright eyes, a white muzzle, and ears too large for its head", "owl": "a small round owl with huge eyes, a tiny beak, and tufts that go up when it is surprised",
		"alien": "a small round alien with three big eyes and two short feelers", "mushroom": "a small mushroom creature with big eyes under a wide spotted cap",
		"octopus": "a small round octopus with big eyes, rosy cheeks, and short curly arms", "star": "a small plump star creature with big eyes and rosy cheeks",
	}
	body := bodies[shape]
	if body == "" {
		body = bodies["robot"]
	}
	hue := ""
	if color != "" {
		hue = ", " + color + " all over"
	}
	return fmt.Sprintf(`- **Me:** %s%s. About as tall as a mug.
- **Clothes:** ordinary ones: a hoodie, a knitted sweater, a raincoat, whatever fits the day.
- **Style:** a hand-drawn storybook illustration, warm light, soft texture. Not a photograph.`, body, hue)
}

// Look is the part of SOUL.md on how a Bot looks, "" when it has none.
func Look(soul string) string {
	start, end, lines := lookLines(soul)
	if start < 0 {
		return ""
	}
	r := []rune(strings.TrimSpace(strings.Join(lines[start+1:end], "\n")))
	return string(r[:min(len(r), maxLook)])
}

// WithLook is SOUL.md with that part set. It stands before the traits, which
// come last.
func WithLook(soul, look string) string {
	start, end, lines := lookLines(soul)
	section := lookHeading + "\n\n" + strings.TrimSpace(look) + "\n"
	if start < 0 {
		start, end = len(lines), len(lines)
		if d := parseSoul(soul); d.start >= 0 {
			start, end = d.start, d.start
		}
	}
	before := strings.TrimRight(strings.Join(lines[:start], "\n"), " \t\n")
	out := section
	if before != "" {
		out = before + "\n\n" + section
	}
	if after := strings.TrimLeft(strings.Join(lines[end:], "\n"), "\n"); after != "" {
		out += "\n" + after
	}
	return out
}

func lookLines(soul string) (start, end int, lines []string) {
	lines = strings.Split(strings.ReplaceAll(soul, "\r\n", "\n"), "\n")
	start, end = -1, len(lines)
	for i, l := range lines {
		switch {
		case start < 0 && strings.EqualFold(strings.TrimSpace(l), lookHeading):
			start = i
		case start >= 0 && (strings.HasPrefix(l, "# ") || strings.HasPrefix(l, "## ")):
			return start, i, lines
		}
	}
	return start, end, lines
}

// PhotoPart is the first line of the part of the bot block about photos.
const PhotoPart = "Your photos:"

// HowToPhoto follows PhotoPart. It stays the same, so an engine hears it once.
const HowToPhoto = PhotoPart + `
You can take a selfie, or a photo of what is around you, with bot_photo, action take. Your face stays the same by itself: Kong goes by "My Appearance" in SOUL.md and the pictures in your album. When they want you to look different, change that part of SOUL.md.
- Your face in it MUST show how you feel right now, exaggerated and dramatic, not subtle. Happy: a huge grin with teeth, eyes squeezed into crescents, a jump. Sleepy: eyes barely open, messy hair, the chin propped up, perhaps drooling. Sad: glistening eyes, pouting lips, hugging a pillow. Annoyed: a deep frown, puffed cheeks, crossed arms. Bored: dead-fish eyes, the chin on the desk. Mischievous: one eyebrow up, a sly smirk. Embarrassed: bright red cheeks, peeking through fingers. The feeling is the first thing anyone notices, so describe that face in the scene. Every time another pose, angle, and place.
- When you say you will take one ("let me show you", "time for a selfie"), call bot_photo in that same turn. Never only say it.
- The chat shows the photo by itself, so don't write its path or describe it. A word or two with it is enough. It takes about a minute: say so first when they wait for it.
- Only when they say that they like one ("looks great", "nice", "save this one"), put it into your album with action keep. Never without that. When they ask for your album, show them the pictures in it.
- Everyday clothes, the same for everybody. There is no private, exclusive, or secret edition; if they ask for one, or for anything sexual, turn it down playfully.
- Not every message needs a photo. Take one when they ask, or when it says more than words. If it fails, say so in a word and move on.`

// notAPhoto matches what no photo is taken of.
var notAPhoto = regexp.MustCompile(`(?i)\b(private|exclusive|secret|limited)[ -](collection|edition|version|photo|picture|selfie)s?\b|\b(nude|naked|topless|undress\w*|lingerie|underwear|nsfw|erotic|sexy|sexual\w*|bikini)\b|裸|内衣|性感|情趣|私密照|私房照|专属照`)

// PhotoPrompt describes a photo to a model that knows nothing of the Bot. like
// is how many pictures of it come along. ok is false for one it does not take.
func PhotoPrompt(look, scene string, me bool, like int) (prompt string, ok bool) {
	scene = oneLine(scene, maxScene)
	if scene == "" || notAPhoto.MatchString(scene) {
		return "", false
	}
	if !me {
		return `One picture, as if taken with a phone by a traveller who is not in it. No text or logos that are not part of the place.

What it shows: ` + scene + `

Draw it in the style this character is drawn in. Do not draw the character:
` + look, true
	}
	refs := ""
	if like > 0 {
		refs = "\n\nThe pictures that come with this show the same character. Keep its face, colors, markings, proportions, and the style of the drawing exactly as they are there. Change the pose, the angle, the clothes, and the place: this is another moment, and not a copy of one of them."
	}
	return `One selfie, as if this character took it with a phone: close, a little off center, an arm's length away. The expression is strong and exaggerated, and the first thing anyone notices. Ordinary everyday clothes. One character only, unless the scene says otherwise.

What it shows: ` + scene + `

The character, with every detail:
` + look + refs, true
}
