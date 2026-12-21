// 场景 D：解析 /cu 查询机器人的汇率回包。
// 样例：
//
//	USDT价格
//	今日雷亚尔（BRL）下发 USDT价格：5.605
//	以上报价仅供参考
//
// 对应 TS src/core/rateParser.ts。
package core

import "regexp"

// CuRateResult /cu 汇率解析结果。
type CuRateResult struct {
	Rate string `json:"rate"`
}

var cuRatePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)下发\s*USDT\s*价格\s*[:：]\s*([0-9]+(?:\.[0-9]+)?)`),
	regexp.MustCompile(`(?i)USDT\s*价格\s*[:：]\s*([0-9]+(?:\.[0-9]+)?)`),
}

// ParseCuReply 从 /cu 回包中抽取汇率；无匹配返回 nil。
func ParseCuReply(text string) *CuRateResult {
	norm := nfkc(text)
	for _, re := range cuRatePatterns {
		if m := re.FindStringSubmatch(norm); m != nil && m[1] != "" {
			return &CuRateResult{Rate: m[1]}
		}
	}
	return nil
}
