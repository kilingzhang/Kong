package archlint

import (
	"fmt"
	"strings"
)

// Rule codes emitted by the architecture linter.
const (
	CodeLayer      = "ARCH-LAYER"
	CodeNaming     = "ARCH-NAMING"
	CodeWrapper    = "ARCH-WRAPPER"
	CodeState      = "ARCH-STATE"
	CodeGlobalMap  = "ARCH-GLOBAL-MAP"
	CodeSize       = "ARCH-SIZE"
	CodeParams     = "ARCH-PARAMS"
	CodeSubproc    = "ARCH-SUBPROC"
	CodeTCC        = "ARCH-TCC"
	CodeDead       = "ARCH-DEAD"
	CodeTestOnly   = "ARCH-TEST-ONLY"
	CodeOrphanPkg    = "ARCH-ORPHAN-PKG"
	CodeDirective    = "ARCH-DIRECTIVE"
	CodeDriverBypass = "ARCH-DRIVER-BYPASS"
)

// Violation represents an architectural invariant failure paired with concrete,
// agent-oriented remediation instructions injected directly into stderr/test output.
type Violation struct {
	File        string
	Line        int
	Col         int
	Code        string
	Summary     string
	Rule        string
	Remediation string
}

// Format renders the 3-part remediation diagnostic (Violation + Rule + Remediation)
// prefixed with standard compiler file:line:col coordinates.
func (v Violation) Format() string {
	line := v.Line
	if line <= 0 {
		line = 1
	}
	col := v.Col
	if col <= 0 {
		col = 1
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s:%d:%d: [%s] %s\n", v.File, line, col, v.Code, v.Summary)
	fmt.Fprintf(&b, "  规则: %s\n", v.Rule)
	fmt.Fprintf(&b, "  修复指令: %s", v.Remediation)
	return b.String()
}

// FormatViolations formats a slice of violations with a concise summary footer.
func FormatViolations(vs []Violation) string {
	if len(vs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(vs)+1)
	for _, v := range vs {
		parts = append(parts, v.Format())
	}
	parts = append(parts, fmt.Sprintf(
		"archlint: 共检测到 %d 处架构约束违规。请按上述每条【修复指令】就地修正代码；若本次清理消除了历史遗留项，可运行 `go run ./script/archlint --update-baseline` 下调棘轮基线（该命令仅允许单向收紧，不会放行新增违规）。",
		len(vs),
	))
	return strings.Join(parts, "\n\n")
}
