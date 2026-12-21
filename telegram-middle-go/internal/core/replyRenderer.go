// 通用话术模板渲染：把 {key} 替换为变量值；未提供的占位符保持原样。
// 例：RenderTemplate("代收{collect}% 代付{payout}%", {"collect": 3.2, "payout": 1}) → "代收3.2% 代付1%"
// 对应 TS src/core/replyRenderer.ts。
package core

import "regexp"

// TemplateVars 模板变量（nil 值视为“未提供”，占位符保持原样）。
type TemplateVars map[string]any

var templateVarRe = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// RenderTemplate 替换模板中的 {key} 占位符；未提供（或 nil）的占位符保持原样。
func RenderTemplate(template string, vars TemplateVars) string {
	return templateVarRe.ReplaceAllStringFunc(template, func(whole string) string {
		name := templateVarRe.FindStringSubmatch(whole)[1]
		v, ok := vars[name]
		if !ok || v == nil {
			return whole
		}
		return jsString(v)
	})
}

// FormatPercent 百分比数字格式化：去掉多余的 0（3.20 → 3.2，3.00 → 3）。
func FormatPercent(v float64) string {
	return jsNumToString(v)
}
