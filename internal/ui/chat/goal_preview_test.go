package chat

import "testing"

func TestGoalPreviewLeavesNoHoleBetweenChineseLines(t *testing.T) {
	for in, want := range map[string]string{
		"每样一个人负责。\n先问我再做。":    "每样一个人负责。先问我再做。",
		"先跑测试\n再合并":           "先跑测试再合并",
		"先跑测试。\r\nThen merge": "先跑测试。Then merge",
		"先跑测试\nThen merge":    "先跑测试\nThen merge",
		"Run it.\nThen merge": "Run it.\nThen merge",
		"一段。\n\n二段。":          "一段。\n\n二段。",
	} {
		if got := joinWideLines(in); got != want {
			t.Errorf("joinWideLines(%q) = %q, want %q", in, got, want)
		}
	}
}
