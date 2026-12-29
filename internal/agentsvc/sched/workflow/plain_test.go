//go:build !ios && !android

package workflow

import (
	"strings"
	"testing"
)

func TestASentenceForTheUserIsPlain(t *testing.T) {
	const wanted = "给 notes 加一个删除功能：python3 notes.py rm 2 就删掉第二条。"
	for _, plain := range []string{
		"One note can be deleted by its number, and a wrong number is explained.",
		"按编号就能删掉一条笔记，删之前会先把内容给你看。",
		"写 notes.py rm 2 就删掉第二条，编号不对会说清楚。",
		"The app opens in half a second on an iPhone 17, e.g. after a restart.",
		"GitHub sign-in works again: the button leads to github.com.",
		"The page is built with Node.js 26 now.",
		"价格从 9.9 元改成 12 元 - 只改了首页。",
	} {
		if why := notPlain(plain, wanted); why != "" {
			t.Errorf("%q: %s", plain, why)
		}
	}
	for text, says := range map[string]string{
		"已添加按编号删除。README 和测试已更新，python3 -m unittest 通过。": "python3 -m unittest",
		"The title in web/title.txt is spelled right.":   "web/title.txt",
		"`remove` prints the note first.":                "`remove`",
		"remove() prints the note first.":                "remove()",
		"The note_id is checked.":                        "note_id",
		strings.Repeat("One note can be deleted. ", 9):   "longer than a sentence",
	} {
		if why := notPlain(text, wanted); !strings.Contains(why, says) {
			t.Errorf("%q: %q, want it to name %s", text, why, says)
		}
	}
}
