package core_test

import (
	"testing"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/scenario"
)

// loadPixPack 加载磁盘上的 pix 场景包（core 的外部测试包可用，避免与 scenario→core 形成循环）。
func loadPixPack(t *testing.T) *scenario.ScenarioPack {
	t.Helper()
	p, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		t.Fatalf("load pix pack: %v", err)
	}
	return p
}

func candidateValues(cands []core.OrderNoCandidate) []string {
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.Value)
	}
	return out
}
