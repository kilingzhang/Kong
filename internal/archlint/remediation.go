package archlint

import (
	"fmt"
	"strings"
)

// Rule codes emitted by the architecture linter.
const (
	CodeLayer        = "ARCH-LAYER"
	CodeNaming       = "ARCH-NAMING"
	CodeWrapper      = "ARCH-WRAPPER"
	CodeState        = "ARCH-STATE"
	CodeGlobalMap    = "ARCH-GLOBAL-MAP"
	CodeSize         = "ARCH-SIZE"
	CodeParams       = "ARCH-PARAMS"
	CodeSubproc      = "ARCH-SUBPROC"
	CodeTCC          = "ARCH-TCC"
	CodeDead         = "ARCH-DEAD"
	CodeTestOnly     = "ARCH-TEST-ONLY"
	CodeOrphanPkg    = "ARCH-ORPHAN-PKG"
	CodeDirective    = "ARCH-DIRECTIVE"
	CodeDriverBypass = "ARCH-DRIVER-BYPASS"
	CodeUnsafeExec   = "ARCH-UNSAFE-EXEC"
	CodeScrollGuard  = "ARCH-SCROLL-GUARD"
	CodeTypeScale    = "ARCH-TYPE-SCALE"
	CodeRoundDot     = "ARCH-ROUND-DOT"
	CodeFingerDrag   = "ARCH-FINGER-DRAG"
	CodeIncident     = "ARCH-INCIDENT"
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
		"archlint: 共检测到 %d 处架构约束违规。全仓实行零豁免静态检查，请按上述每条【修复指令】直接修正代码。",
		len(vs),
	))
	return strings.Join(parts, "\n\n")
}
