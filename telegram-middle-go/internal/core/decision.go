// 确定性裁决引擎：读取 scenario pack 的 decision_table.yaml，按 order 表驱动求值。
// 不在代码里写 if-else 业务分支；新增/调整分支只改 YAML + 单测。
// 对应 TS src/core/decision.ts。
package core

import (
	"fmt"
	"strings"

	"telegram-cs-go/internal/domain"
)

// DecisionReply 裁决上下文里的机器人回包摘要。
type DecisionReply struct {
	Kind            domain.ReplyKind `json:"kind"`
	CallbackOk      bool             `json:"callbackOk"`
	BankFlow        string           `json:"bankFlow"`
	MerchantOrderNo string           `json:"merchantOrderNo"`
}

// DecisionCfg 裁决上下文里的群策略开关。
type DecisionCfg struct {
	ReplyBotAbnormalEnabled bool `json:"replyBotAbnormalEnabled"`
	ReplyBlurryEnabled      bool `json:"replyBlurryEnabled"`
	ReplyNoEidEnabled       bool `json:"replyNoEidEnabled"`
}

// DecisionContext 裁决输入（字段名与 decision_table.yaml 的表达式环境一致）。
type DecisionContext struct {
	Source         domain.Source     `json:"source"`
	Reply          DecisionReply     `json:"reply"`
	OrderType      domain.OrderType  `json:"orderType"`
	ImageState     domain.ImageState `json:"imageState"`
	ImageConfident bool              `json:"imageConfident"`
	EidMatch       domain.EidMatch   `json:"eidMatch"`
	Cfg            DecisionCfg       `json:"cfg"`
}

// RuleActionBranch 分支动作（action: {if, then, else}）。
type RuleActionBranch struct {
	If   string `json:"if"`
	Then string `json:"then"`
	Else string `json:"else"`
}

// DecisionRule 裁决规则。Action 与 Branch 二选一：静态动作时 Action 非空、Branch 为 nil；
// 分支动作时 Branch 非 nil、Action 为空串。
type DecisionRule struct {
	ID          string            `json:"id"`
	When        string            `json:"when"`
	Action      string            `json:"action,omitempty"`
	Branch      *RuleActionBranch `json:"branch,omitempty"`
	Reply       string            `json:"reply,omitempty"`
	Reason      string            `json:"reason,omitempty"`
	Note        string            `json:"note,omitempty"`
	TodoConfirm string            `json:"todoConfirm,omitempty"`
}

// DecisionDefault 未命中任何规则时的默认裁决。
type DecisionDefault struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

// DecisionTable 裁决真值表。
type DecisionTable struct {
	Version   int               `json:"version"`
	Name      string            `json:"name,omitempty"`
	Templates map[string]string `json:"templates"`
	Rules     []DecisionRule    `json:"rules"`
	Default   DecisionDefault   `json:"default"`
}

// DecisionResult 裁决结果。
type DecisionResult struct {
	RuleID    string                `json:"ruleId"`
	Action    domain.DecisionAction `json:"action"`
	ReplyKey  string                `json:"replyKey"`
	Reason    string                `json:"reason"`
	NextState domain.TaskState      `json:"nextState"`
}

var decisionActions = map[string]domain.DecisionAction{
	"REPLY":           domain.ActionReply,
	"REPLY_WITH_FLOW": domain.ActionReplyWithFlow,
	"REPLY_WITH_TEXT": domain.ActionReplyWithText,
	"ASK_ORDER_NO":    domain.ActionAskOrderNo,
	"HUMAN":           domain.ActionHuman,
	"SKIP":            domain.ActionSkip,
}

var decisionNextState = map[domain.DecisionAction]domain.TaskState{
	domain.ActionReply:         domain.StateReplied,
	domain.ActionReplyWithFlow: domain.StateReplied,
	domain.ActionReplyWithText: domain.StateReplied,
	domain.ActionAskOrderNo:    domain.StateAwaitingOrderNo,
	domain.ActionHuman:         domain.StateHuman,
	domain.ActionSkip:          domain.StateSkipped,
}

func assertDecisionAction(a, ruleID string) (domain.DecisionAction, error) {
	if act, ok := decisionActions[a]; ok {
		return act, nil
	}
	return "", fmt.Errorf("规则 %s 的 action 非法: %s", ruleID, a)
}

// ToEnv 把 DecisionContext 转成表达式求值环境（字段名与 decision_table.yaml 一致）。
func ToEnv(ctx DecisionContext) Env {
	return Env{
		"source": string(ctx.Source),
		"reply": map[string]any{
			"kind":              string(ctx.Reply.Kind),
			"callback_ok":       ctx.Reply.CallbackOk,
			"bank_flow":         ctx.Reply.BankFlow,
			"merchant_order_no": ctx.Reply.MerchantOrderNo,
		},
		"order_type":      string(ctx.OrderType),
		"image_state":     string(ctx.ImageState),
		"image_confident": ctx.ImageConfident,
		"eid_match":       string(ctx.EidMatch),
		"cfg": map[string]any{
			"reply_bot_abnormal_enabled": ctx.Cfg.ReplyBotAbnormalEnabled,
			"reply_blurry_enabled":       ctx.Cfg.ReplyBlurryEnabled,
			"reply_no_eid_enabled":       ctx.Cfg.ReplyNoEidEnabled,
		},
	}
}

func rawToString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	switch x := v.(type) {
	case int:
		return jsStrOrEmpty(x)
	case int64:
		return jsStrOrEmpty(x)
	case float64:
		return jsNumToString(x)
	case bool:
		return jsStrOrEmpty(x)
	default:
		return fmt.Sprint(x)
	}
}

// ParseDecisionTable 校验并解析 decision_table.yaml（yaml.v3 解码为 map[string]any / []any 的原始值）。
func ParseDecisionTable(raw any) (*DecisionTable, error) {
	obj, ok := raw.(map[string]any)
	if !ok || obj == nil {
		return nil, fmt.Errorf("decision table 必须是对象")
	}
	rulesRaw, ok := obj["rules"].([]any)
	if !ok {
		return nil, fmt.Errorf("decision table 缺少 rules 数组")
	}

	seen := map[string]bool{}
	rules := make([]DecisionRule, 0, len(rulesRaw))
	for idx, r := range rulesRaw {
		rule, ok := r.(map[string]any)
		if !ok || rule == nil {
			return nil, fmt.Errorf("rules[%d] 缺少 id", idx)
		}
		id := rawToString(rule["id"])
		if id == "" {
			return nil, fmt.Errorf("rules[%d] 缺少 id", idx)
		}
		if seen[id] {
			return nil, fmt.Errorf("规则 id 重复: %s", id)
		}
		seen[id] = true
		when := rawToString(rule["when"])
		if when == "" {
			return nil, fmt.Errorf("规则 %s 缺少 when", id)
		}
		if _, err := CompileCondition(when); err != nil {
			return nil, fmt.Errorf("规则 %s 的 when 非法: %w", id, err)
		}

		parsed := DecisionRule{
			ID:          id,
			When:        when,
			Reply:       rawToString(rule["reply"]),
			Reason:      rawToString(rule["reason"]),
			Note:        rawToString(rule["note"]),
			TodoConfirm: rawToString(rule["todo_confirm"]),
		}
		switch action := rule["action"].(type) {
		case string:
			if _, err := assertDecisionAction(action, id); err != nil {
				return nil, err
			}
			parsed.Action = action
		case map[string]any:
			ifCond := rawToString(action["if"])
			if ifCond == "" {
				return nil, fmt.Errorf("规则 %s 的 action 缺少 if", id)
			}
			if _, err := CompileCondition(ifCond); err != nil {
				return nil, fmt.Errorf("规则 %s 的 action.if 非法: %w", id, err)
			}
			thenAct := rawToString(action["then"])
			if _, err := assertDecisionAction(thenAct, id); err != nil {
				return nil, err
			}
			elseAct := rawToString(action["else"])
			if _, err := assertDecisionAction(elseAct, id); err != nil {
				return nil, err
			}
			parsed.Branch = &RuleActionBranch{If: ifCond, Then: thenAct, Else: elseAct}
		default:
			return nil, fmt.Errorf("规则 %s 的 action 非法", id)
		}
		rules = append(rules, parsed)
	}

	defRaw, _ := obj["default"].(map[string]any)
	defActionStr := "HUMAN"
	if v, exists := defRaw["action"]; exists && v != nil {
		defActionStr = rawToString(v)
	}
	if _, err := assertDecisionAction(defActionStr, "default"); err != nil {
		return nil, err
	}
	defReason := "no_rule_matched"
	if v, exists := defRaw["reason"]; exists && v != nil {
		defReason = rawToString(v)
	}

	templates := map[string]string{}
	if tplRaw, ok := obj["templates"].(map[string]any); ok {
		for k, v := range tplRaw {
			templates[k] = rawToString(v)
		}
	}

	version := 1
	if v, exists := obj["version"]; exists && v != nil {
		if f := jsNumber(v); f == f { // 非 NaN
			version = int(f)
		}
	}
	name := rawToString(obj["name"])

	return &DecisionTable{
		Version:   version,
		Name:      name,
		Templates: templates,
		Rules:     rules,
		Default:   DecisionDefault{Action: defActionStr, Reason: defReason},
	}, nil
}

// CompiledRule 编译后的规则（when / action.if 已编译为条件函数）。
type CompiledRule struct {
	Rule         DecisionRule
	When         Condition
	ActionIf     Condition
	StaticAction domain.DecisionAction // 仅静态动作时有效（Branch == nil）
}

// DecisionEngine 裁决引擎（不可变，可并发使用）。
type DecisionEngine struct {
	table    *DecisionTable
	compiled []CompiledRule
}

// NewDecisionEngine 编译裁决表；规则非法返回 error。
func NewDecisionEngine(table *DecisionTable) (*DecisionEngine, error) {
	if table == nil {
		return nil, fmt.Errorf("裁决表为空")
	}
	compiled := make([]CompiledRule, 0, len(table.Rules))
	for _, rule := range table.Rules {
		when, err := CompileCondition(rule.When)
		if err != nil {
			return nil, fmt.Errorf("规则 %s 的 when 非法: %w", rule.ID, err)
		}
		if rule.Branch == nil {
			static, err := assertDecisionAction(rule.Action, rule.ID)
			if err != nil {
				return nil, err
			}
			compiled = append(compiled, CompiledRule{Rule: rule, When: when, StaticAction: static})
		} else {
			actionIf, err := CompileCondition(rule.Branch.If)
			if err != nil {
				return nil, fmt.Errorf("规则 %s 的 action.if 非法: %w", rule.ID, err)
			}
			compiled = append(compiled, CompiledRule{Rule: rule, When: when, ActionIf: actionIf})
		}
	}
	return &DecisionEngine{table: table, compiled: compiled}, nil
}

// Table 返回底层裁决表。
func (e *DecisionEngine) Table() *DecisionTable { return e.table }

// Decide 按规则书写顺序求值，命中即停；未命中返回 default。
func (e *DecisionEngine) Decide(ctx DecisionContext) DecisionResult {
	env := ToEnv(ctx)
	for i := range e.compiled {
		c := &e.compiled[i]
		if !c.When(env) {
			continue
		}
		var action domain.DecisionAction
		if c.Rule.Branch == nil {
			action = c.StaticAction
		} else {
			raw := c.Rule.Branch.Else
			if c.ActionIf(env) {
				raw = c.Rule.Branch.Then
			}
			// 解析期已校验，这里必然合法
			action = decisionActions[raw]
		}
		return DecisionResult{
			RuleID:    c.Rule.ID,
			Action:    action,
			ReplyKey:  c.Rule.Reply,
			Reason:    c.Rule.Reason,
			NextState: decisionNextState[action],
		}
	}
	action := decisionActions[e.table.Default.Action]
	return DecisionResult{
		RuleID:    "DEFAULT",
		Action:    action,
		ReplyKey:  "",
		Reason:    e.table.Default.Reason,
		NextState: decisionNextState[action],
	}
}

// RenderReply 按模板 key 渲染最终话术：{bank_flow} / {merchant_order_no} 占位符；未提供时替换为空串。
func (e *DecisionEngine) RenderReply(replyKey string, vars map[string]string) (string, error) {
	tpl, ok := e.table.Templates[replyKey]
	if !ok {
		return "", fmt.Errorf("未找到话术模板: %s", replyKey)
	}
	tpl = strings.ReplaceAll(tpl, "{bank_flow}", vars["bank_flow"])
	tpl = strings.ReplaceAll(tpl, "{merchant_order_no}", vars["merchant_order_no"])
	return tpl, nil
}
