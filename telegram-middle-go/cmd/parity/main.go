// TS/Go 纯函数对拍（Go 侧）：读取 fixtures/parity/cases.json，每个用例输出一行规范化 JSON。
// 用法：go run ./cmd/parity -fixtures fixtures/parity/cases.json
// 与 TS 版 `node scripts/parity.ts <cases.json>`（在 TS 仓库）输出逐行 diff，必须为空。
// 详见 docs/04-Go重写方案.md §7.2。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/scenario"
)

type fixtureCase struct {
	Name  string          `json:"name"`
	Kind  string          `json:"kind"`
	Input json.RawMessage `json:"input"`
}

type fixtureFile struct {
	Cases []fixtureCase `json:"cases"`
}

type outLine struct {
	Case   string `json:"case"`
	Result any    `json:"result"`
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("parity", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fixtures := fs.String("fixtures", "fixtures/parity/cases.json", "对拍用例文件")
	packDir := fs.String("pack", "scenario-packs/pix", "场景包目录")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	pack, err := scenario.LoadDir(*packDir)
	if err != nil {
		fmt.Fprintf(stderr, "加载场景包失败: %v\n", err)
		return 1
	}
	engine, err := core.NewDecisionEngine(pack.DecisionTable)
	if err != nil {
		fmt.Fprintf(stderr, "编译裁决表失败: %v\n", err)
		return 1
	}
	raw, err := os.ReadFile(*fixtures)
	if err != nil {
		fmt.Fprintf(stderr, "读取用例失败: %v\n", err)
		return 1
	}
	var spec fixtureFile
	if err := json.Unmarshal(raw, &spec); err != nil {
		fmt.Fprintf(stderr, "解析用例失败: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	for _, c := range spec.Cases {
		result, err := handle(pack, engine, c.Kind, c.Input)
		if err != nil {
			fmt.Fprintf(stderr, "用例 %s (%s): %v\n", c.Name, c.Kind, err)
			return 1
		}
		if err := enc.Encode(outLine{Case: c.Name, Result: result}); err != nil {
			fmt.Fprintf(stderr, "写出失败: %v\n", err)
			return 1
		}
	}
	return 0
}

func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func handle(pack *scenario.ScenarioPack, engine *core.DecisionEngine, kind string, raw json.RawMessage) (any, error) {
	switch kind {
	case "decision":
		return handleDecision(engine, raw)
	case "reply_parse":
		var in struct {
			Text string `json:"text"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		r := core.ParseReplyWithConfig(in.Text, pack.Config.ReplyParser)
		return map[string]any{
			"kind":    string(r.Kind),
			"parseOk": r.ParseOk,
			"flags": map[string]any{
				"refunded":   r.Flags.Refunded,
				"failed":     r.Flags.Failed,
				"pending":    r.Flags.Pending,
				"callbackOk": r.Flags.CallbackOk,
				"notFound":   r.Flags.NotFound,
			},
			"merchantOrderNo": r.MerchantOrderNo,
			"bankFlow":        r.BankFlow,
			"statusText":      r.StatusText,
			"orderType":       string(r.OrderType),
			"failureReason":   r.FailureReason,
			"intermediate":    r.Intermediate,
			"contradiction":   r.Contradiction,
		}, nil
	case "order_no":
		var in struct {
			Text    string   `json:"text"`
			OrderNo *string  `json:"orderNo"`
			Tokens  []string `json:"tokens"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		cfg := pack.Config.OrderNo
		cands := core.ExtractOrderNoCandidates(in.Text, cfg)
		outCands := make([]map[string]any, 0, len(cands))
		for _, c := range cands {
			outCands = append(outCands, map[string]any{"value": c.Value, "labelled": c.Labelled})
		}
		var exists any
		if in.OrderNo != nil {
			exists = core.OrderNoExistsInText(*in.OrderNo, in.Text, cfg)
		}
		valid := make([]bool, 0, len(in.Tokens))
		for _, t := range in.Tokens {
			valid = append(valid, core.IsValidOrderNoToken(t, cfg))
		}
		return map[string]any{"candidates": outCands, "exists": exists, "valid": valid}, nil
	case "eid_validate":
		var in struct {
			Value string `json:"value"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		v := core.ValidateEid(in.Value)
		var kindOut, reasonOut any
		if v.Kind != "" {
			kindOut = v.Kind
		}
		if v.Reason != "" {
			reasonOut = v.Reason
		}
		return map[string]any{"ok": v.OK, "kind": kindOut, "reason": reasonOut}, nil
	case "eid_find":
		var in struct {
			Text string `json:"text"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		return map[string]any{"eids": core.FindEidsInText(in.Text)}, nil
	case "eid_distance":
		var in struct {
			A string `json:"a"`
			B string `json:"b"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		return map[string]any{"distance": core.EidFoldedDistance(in.A, in.B)}, nil
	case "eid_conflict":
		var in struct {
			Eids []string `json:"eids"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		return map[string]any{"conflict": core.DetectEidConflict(in.Eids, core.DefaultEidConfig)}, nil
	case "eid_match":
		var in struct {
			ImageEid       string `json:"imageEid"`
			BotBankFlow    string `json:"botBankFlow"`
			ImageConfident bool   `json:"imageConfident"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		verdict := core.EidMatchVerdict(in.ImageEid, in.BotBankFlow, in.ImageConfident, core.DefaultEidConfig)
		return map[string]any{"verdict": string(verdict)}, nil
	case "eid_join":
		var in struct {
			FirstLineLen *int `json:"firstLineLen"`
			EidLength    int  `json:"eidLength"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		var policy any
		if in.FirstLineLen != nil {
			policy = core.LineJoinPolicy(*in.FirstLineLen, core.DefaultEidConfig)
		}
		violates := core.ViolatesLineJoinRule(in.FirstLineLen, in.EidLength, core.DefaultEidConfig)
		return map[string]any{"policy": policy, "violates": violates}, nil
	case "quick_intent":
		var in struct {
			Text     string `json:"text"`
			VipGroup bool   `json:"vipGroup"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		m := core.MatchQuickIntent(in.Text, pack.Config.Quick, in.VipGroup)
		if m == nil {
			return nil, nil
		}
		return map[string]any{"intent": m.Intent, "groupKey": m.GroupKey, "matchedKeyword": m.MatchedKeyword, "isVip": m.IsVip}, nil
	case "normalize_match":
		var in struct {
			Text string `json:"text"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		return core.NormalizeForMatch(in.Text), nil
	case "guardrails":
		var in struct {
			Extraction      core.AiExtraction `json:"extraction"`
			UserText        string            `json:"userText"`
			OcrLineLen      *int              `json:"ocrLineLen"`
			OcrCandidateEid *string           `json:"ocrCandidateEid"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		ocrCand := ""
		if in.OcrCandidateEid != nil {
			ocrCand = *in.OcrCandidateEid
		}
		r := core.ApplyGuardrails(core.GuardrailInput{
			Extraction:      in.Extraction,
			UserText:        in.UserText,
			OcrLineLen:      in.OcrLineLen,
			OcrCandidateEid: ocrCand,
			OrderNoCfg:      pack.Config.OrderNo,
		})
		var corrected any
		if r.Corrected != nil {
			corrected = *r.Corrected
		}
		return map[string]any{
			"ok":         r.OK,
			"violations": r.Violations,
			"intent":     string(r.Intent),
			"orderNo":    r.OrderNo,
			"paymentEid": r.PaymentEid,
			"refundEid":  r.RefundEid,
			"corrected":  corrected,
		}, nil
	case "payout_receipt":
		var in struct {
			Text string `json:"text"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		q := pack.Config.Quick
		r := core.ParsePayoutReceipt(in.Text, core.PayoutReceiptConfig{
			SuccessKeywords: q.PayoutSuccessKeywords,
			FailureKeywords: q.PayoutFailureKeywords,
		})
		if r == nil {
			return nil, nil
		}
		return map[string]any{"kind": r.Kind, "reason": r.Reason, "fields": r.Fields}, nil
	case "cu_rate":
		var in struct {
			Text string `json:"text"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		r := core.ParseCuReply(in.Text)
		if r == nil {
			return nil, nil
		}
		return map[string]any{"rate": r.Rate}, nil
	case "render":
		var in struct {
			Template string         `json:"template"`
			Vars     map[string]any `json:"vars"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		return core.RenderTemplate(in.Template, core.TemplateVars(in.Vars)), nil
	case "format_percent":
		var in struct {
			Value float64 `json:"value"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		return core.FormatPercent(in.Value), nil
	case "state":
		var in struct {
			From  string `json:"from"`
			Event string `json:"event"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		next, ok := core.TryTransition(domain.TaskState(in.From), core.TaskEvent(in.Event))
		if !ok {
			return nil, nil
		}
		return string(next), nil
	case "expr":
		var in struct {
			Expr string         `json:"expr"`
			Env  map[string]any `json:"env"`
		}
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		cond, err := core.CompileCondition(in.Expr)
		if err != nil {
			return map[string]any{"ok": nil, "error": err.Error()}, nil
		}
		return map[string]any{"ok": cond(core.Env(in.Env)), "error": nil}, nil
	default:
		return nil, fmt.Errorf("未知用例类型: %s", kind)
	}
}

func handleDecision(engine *core.DecisionEngine, raw json.RawMessage) (any, error) {
	var in struct {
		Source *string `json:"source"`
		Reply  *struct {
			Kind            *string `json:"kind"`
			CallbackOk      *bool   `json:"callbackOk"`
			BankFlow        *string `json:"bankFlow"`
			MerchantOrderNo *string `json:"merchantOrderNo"`
		} `json:"reply"`
		OrderType      *string `json:"orderType"`
		ImageState     *string `json:"imageState"`
		ImageConfident *bool   `json:"imageConfident"`
		EidMatch       *string `json:"eidMatch"`
		Cfg            *struct {
			ReplyBotAbnormalEnabled *bool `json:"replyBotAbnormalEnabled"`
			ReplyBlurryEnabled      *bool `json:"replyBlurryEnabled"`
			ReplyNoEidEnabled       *bool `json:"replyNoEidEnabled"`
		} `json:"cfg"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	ctx := core.DecisionContext{
		Source:         domain.SourceNone,
		Reply:          core.DecisionReply{Kind: domain.ReplyFound},
		OrderType:      domain.OrderCollect,
		ImageState:     domain.ImageNone,
		ImageConfident: true,
		EidMatch:       domain.EidMatchNotApplicable,
		Cfg:            core.DecisionCfg{ReplyBotAbnormalEnabled: true, ReplyBlurryEnabled: false, ReplyNoEidEnabled: false},
	}
	if in.Source != nil {
		ctx.Source = domain.Source(*in.Source)
	}
	if in.Reply != nil {
		if in.Reply.Kind != nil {
			ctx.Reply.Kind = domain.ReplyKind(*in.Reply.Kind)
		}
		if in.Reply.CallbackOk != nil {
			ctx.Reply.CallbackOk = *in.Reply.CallbackOk
		}
		if in.Reply.BankFlow != nil {
			ctx.Reply.BankFlow = *in.Reply.BankFlow
		}
		if in.Reply.MerchantOrderNo != nil {
			ctx.Reply.MerchantOrderNo = *in.Reply.MerchantOrderNo
		}
	}
	if in.OrderType != nil {
		ctx.OrderType = domain.OrderType(*in.OrderType)
	}
	if in.ImageState != nil {
		ctx.ImageState = domain.ImageState(*in.ImageState)
	}
	if in.ImageConfident != nil {
		ctx.ImageConfident = *in.ImageConfident
	}
	if in.EidMatch != nil {
		ctx.EidMatch = domain.EidMatch(*in.EidMatch)
	}
	if in.Cfg != nil {
		if in.Cfg.ReplyBotAbnormalEnabled != nil {
			ctx.Cfg.ReplyBotAbnormalEnabled = *in.Cfg.ReplyBotAbnormalEnabled
		}
		if in.Cfg.ReplyBlurryEnabled != nil {
			ctx.Cfg.ReplyBlurryEnabled = *in.Cfg.ReplyBlurryEnabled
		}
		if in.Cfg.ReplyNoEidEnabled != nil {
			ctx.Cfg.ReplyNoEidEnabled = *in.Cfg.ReplyNoEidEnabled
		}
	}

	res := engine.Decide(ctx)
	replyText := ""
	if res.ReplyKey != "" {
		t, err := engine.RenderReply(res.ReplyKey, map[string]string{
			"bank_flow":         ctx.Reply.BankFlow,
			"merchant_order_no": ctx.Reply.MerchantOrderNo,
		})
		if err != nil {
			return nil, err
		}
		replyText = t
	}
	return map[string]any{
		"ruleId":    res.RuleID,
		"action":    string(res.Action),
		"replyKey":  res.ReplyKey,
		"replyText": replyText,
		"nextState": string(res.NextState),
		"reason":    res.Reason,
	}, nil
}
