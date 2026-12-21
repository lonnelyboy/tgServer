package core

import (
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

// nfkc 对应 JS 的 String.prototype.normalize('NFKC')。
func nfkc(s string) string { return norm.NFKC.String(s) }

// jsLen 对应 JS 字符串的 .length（UTF-16 码元数）。
// 关键词/订单号/流水号等均为 BMP 字符或 ASCII 时与 rune 数一致，这里保持与 TS 完全一致。
func jsLen(s string) int { return len(utf16.Encode([]rune(s))) }

// jsStrOrEmpty 近似 TS 的 String(v ?? ”)：nil → ”，字符串原样，数字/布尔按 JS String() 输出。
func jsStrOrEmpty(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return jsNumToString(x)
	case float32:
		return jsNumToString(float64(x))
	default:
		return ""
	}
}

// jsString 近似 TS 的 String(v)（含 null → "null"）。
func jsString(v any) string {
	if v == nil {
		return "null"
	}
	if s, ok := v.(string); ok {
		return s
	}
	if s := jsStrOrEmpty(v); s != "" {
		return s
	}
	return ""
}

// jsNumToString 近似 JS 的 Number → String：3.0 → "3"，3.2 → "3.2"，-0 → "0"，
// 1234567.89 → "1234567.89"，1e21 → "1e+21"，1e-7 → "1e-7"。
// JS 规则：取最短十进制数字；指数在 [-6, 20] 内用定点表示，否则用指数表示。
func jsNumToString(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	if f == 0 {
		return "0"
	}
	es := strconv.FormatFloat(f, 'e', -1, 64) // 例如 "1.23456789e+06"
	ePos := strings.IndexByte(es, 'e')
	exp, _ := strconv.Atoi(es[ePos+1:])
	if exp >= -6 && exp <= 20 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	mant := es[:ePos]
	sign := "+"
	if exp < 0 {
		sign = "-"
		exp = -exp
	}
	return mant + "e" + sign + strconv.Itoa(exp)
}

// FormatRate 对应 TS quickRouter 的 formatRate / settings 校验消息里的 String(Number(v))：
// 5.6050 → "5.605"，5.6000 → "5.6"，NaN → "NaN"，+Inf → "Infinity"。
func FormatRate(rate float64) string { return jsNumToString(rate) }

// jsNumber 近似 JS 的 Number(v)。
func jsNumber(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case uint64:
		return float64(x)
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return math.NaN()
		}
		return f
	default:
		return math.NaN()
	}
}

// jsTruthy 近似 JS 的 Boolean(v)。
func jsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0 && !math.IsNaN(x)
	case float32:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	default:
		// 对象 / 数组在 JS 中恒为真
		return true
	}
}

// jsStrictEqual 近似 JS 的 ===（用于表达式求值；仅覆盖本项目 env 会出现的值类型）。
func jsStrictEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if af, ok := asNumber(a); ok {
		if bf, ok := asNumber(b); ok {
			return af == bf
		}
		return false
	}
	switch x := a.(type) {
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	default:
		// JS 对象按引用比较：同一个 map 实例相等，不同实例（即使内容相同）不等
		ra, rb := reflect.ValueOf(a), reflect.ValueOf(b)
		if ra.Kind() == reflect.Map && rb.Kind() == reflect.Map && ra.Type() == rb.Type() {
			return ra.Pointer() == rb.Pointer()
		}
		return false
	}
}

func asNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

// containsString 判断字符串是否在切片中（对应 JS Array.prototype.includes）。
func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
