// 32 位 PIX 流水号（E 收款 / D 退款）校验、折行规则、形近折叠与编辑距离。
// 对应 TS src/core/eid.ts。
package core

import (
	"regexp"
	"strconv"
	"strings"

	"telegram-cs-go/internal/domain"
)

// EID 类型前缀。
const (
	EidKindE = "E"
	EidKindD = "D"
)

// 折行策略（LineJoinPolicy 返回值）。
const (
	LineJoinSingleLineOnly = "single_line_only"
	LineJoinMayJoin        = "may_join"
)

// EidValidation 流水号校验结果；OK 时 Reason 为空，Kind 为 "E"/"D"；失败时 Kind 为空。
type EidValidation struct {
	OK     bool
	Kind   string
	Reason string
}

// DefaultEidConfig 与 TS DEFAULT_EID_CONFIG 一致（EidConfig 类型定义见 config.go）。
var DefaultEidConfig = EidConfig{
	Length:               32,
	NoJoinIfFirstLineGte: 30,
	MaxLines:             3,
	ConflictEditDistance: 3,
	MatchTolerance:       2,
}

var (
	eidRe      = regexp.MustCompile(`^([ED])([A-Za-z0-9]{8})([0-9]{12})([A-Za-z0-9]{11})$`)
	eidTokenRe = regexp.MustCompile(`[ED][A-Za-z0-9]{31}`)
)

// ValidateEid 校验 32 位 EID：E/D + 8 位机构号 + 12 位时间 yyyyMMddHHmm + 11 位字母数字。
func ValidateEid(value string) EidValidation {
	if len(value) != 32 {
		return EidValidation{OK: false, Reason: "length"}
	}
	m := eidRe.FindStringSubmatch(value)
	if m == nil {
		return EidValidation{OK: false, Reason: "pattern"}
	}
	kind := m[1]
	timePart := m[3]
	yyyy, _ := strconv.Atoi(timePart[0:4])
	MM, _ := strconv.Atoi(timePart[4:6])
	dd, _ := strconv.Atoi(timePart[6:8])
	HH, _ := strconv.Atoi(timePart[8:10])
	mm, _ := strconv.Atoi(timePart[10:12])
	if yyyy < 2020 || yyyy > 2099 {
		return EidValidation{Reason: "time_year"}
	}
	if MM < 1 || MM > 12 {
		return EidValidation{Reason: "time_month"}
	}
	if dd < 1 || dd > 31 {
		return EidValidation{Reason: "time_day"}
	}
	if HH < 0 || HH > 23 {
		return EidValidation{Reason: "time_hour"}
	}
	if mm < 0 || mm > 59 {
		return EidValidation{Reason: "time_minute"}
	}
	return EidValidation{OK: true, Kind: kind}
}

// LineJoinPolicy 折行铁律：首行 >= 30 字符时只允许单行；< 30 时才允许拼接下一行。
func LineJoinPolicy(firstLineLen int, cfg EidConfig) string {
	if firstLineLen >= cfg.NoJoinIfFirstLineGte {
		return LineJoinSingleLineOnly
	}
	return LineJoinMayJoin
}

// ViolatesLineJoinRule 护栏 1：首行字符数在 [30, 32) 却又输出了 32 位流水 → 违规拼接。
// firstLineLen 为 nil 表示无图/无法计算（不违规）。
func ViolatesLineJoinRule(firstLineLen *int, eidLength int, cfg EidConfig) bool {
	if firstLineLen == nil {
		return false
	}
	return *firstLineLen >= cfg.NoJoinIfFirstLineGte && *firstLineLen < cfg.Length && eidLength == cfg.Length
}

// FoldForCompare 形近折叠：只用于“两份独立识别结果比对”，不用于改写最终输出。
// 取护栏 4 的折叠集：0/O、1/l/I、2/Z、5/S、8/B、6/G（不折叠 E/D 前缀，避免类型混淆）。
func FoldForCompare(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, ch := range s {
		switch ch {
		case 'O', 'o':
			b.WriteByte('0')
		case 'I', 'l', '|':
			b.WriteByte('1')
		case 'Z', 'z':
			b.WriteByte('2')
		case 'S', 's':
			b.WriteByte('5')
		case 'G':
			b.WriteByte('6')
		case 'B':
			b.WriteByte('8')
		default:
			b.WriteRune(ch)
		}
	}
	return b.String()
}

// EditDistance Levenshtein 编辑距离（按 rune 计；EID 均为 ASCII，与 JS 按码元计一致）。
func EditDistance(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	m, n := len(ra), len(rb)
	if m == 0 {
		return n
	}
	if n == 0 {
		return m
	}
	prev := make([]int, n+1)
	cur := make([]int, n+1)
	for j := 0; j <= n; j++ {
		prev[j] = j
	}
	for i := 1; i <= m; i++ {
		cur[0] = i
		for j := 1; j <= n; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := cur[j-1] + 1
			sub := prev[j-1] + cost
			v := del
			if ins < v {
				v = ins
			}
			if sub < v {
				v = sub
			}
			cur[j] = v
		}
		prev, cur = cur, prev
	}
	return prev[n]
}

// EidFoldedDistance 两份 EID 的折叠后编辑距离（用于 OCR×VLM 交叉核对 / 图 E 号与机器人银行流水比对）。
func EidFoldedDistance(a, b string) int {
	return EditDistance(FoldForCompare(a), FoldForCompare(b))
}

// EidMatchVerdict 图 E 号与机器人银行流水比对：<=2 一致；否则按图片置信度区分“自信不一致 / 不自信”。
func EidMatchVerdict(imageEid, botBankFlow string, imageConfident bool, cfg EidConfig) domain.EidMatch {
	if imageEid == "" || botBankFlow == "" {
		return domain.EidMatchNotApplicable
	}
	d := EidFoldedDistance(imageEid, botBankFlow)
	if d <= cfg.MatchTolerance {
		return domain.EidMatchMatch
	}
	if imageConfident {
		return domain.EidMatchMismatchConf
	}
	return domain.EidMatchMismatchUnsure
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

// FindEidsInText 从 OCR/文本中找出完整 32 位 EID（带边界，避免从更长串中截取）。
// TS 原正则用了 (?<![A-Za-z0-9]) 后行断言；Go RE2 不支持 lookbehind，这里手工检查前后边界。
func FindEidsInText(text string) []string {
	out := []string{}
	for _, loc := range eidTokenRe.FindAllStringIndex(text, -1) {
		start, end := loc[0], loc[1]
		if start > 0 && isASCIIAlnum(text[start-1]) {
			continue
		}
		if end < len(text) && isASCIIAlnum(text[end]) {
			continue
		}
		if ValidateEid(text[start:end]).OK {
			out = append(out, text[start:end])
		}
	}
	return out
}

// DetectEidConflict 冲突检测：同类型（同为 E 或同为 D）两个不同号且编辑距离 >= 3 → 冲突。
func DetectEidConflict(eids []string, cfg EidConfig) bool {
	for i := 0; i < len(eids); i++ {
		for j := i + 1; j < len(eids); j++ {
			a, b := eids[i], eids[j]
			if a == b {
				continue
			}
			va := ValidateEid(a)
			vb := ValidateEid(b)
			if !va.OK || !vb.OK || va.Kind != vb.Kind {
				continue
			}
			if EidFoldedDistance(a, b) >= cfg.ConflictEditDistance {
				return true
			}
		}
	}
	return false
}
