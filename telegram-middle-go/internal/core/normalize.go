package core

import (
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// jsWhitespace 与 JS 正则 \s 等价的空白字符集合（Go 的 \s 只有 ASCII 空白）。
const jsWhitespace = `[\t\n\v\f\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]+`

var keywordSpaceRe = regexp.MustCompile(jsWhitespace)

// NormalizeKeyword 关键词归一化：NFKC → 小写 → 去空白。
// 对应 TS settings.ts / pg.ts / quickIntent.ts 中的 normalizeKeyword（NFKC、转小写、去除全部空白）。
func NormalizeKeyword(k string) string {
	return keywordSpaceRe.ReplaceAllString(strings.ToLower(norm.NFKC.String(k)), "")
}
