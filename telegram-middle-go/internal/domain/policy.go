package domain

// NewGroupPolicy 群策略默认值（对应 TS src/domain/policy.ts 的 newGroupPolicy，无覆盖项版本）。
func NewGroupPolicy(chatID int64, accountID string) GroupPolicy {
	return GroupPolicy{
		TenantID:                "default",
		ChatID:                  chatID,
		AccountID:               accountID,
		Enabled:                 true,
		TestRecognize:           false,
		HumanTakeover:           false,
		TriggerMode:             "all",
		Keywords:                []string{},
		CooldownSec:             3,
		MaxMessageAgeSec:        300,
		HandledLookAhead:        5,
		ReplyWithoutQuote:       false,
		ReplyDelayMinMs:         0,
		ReplyDelayMaxMs:         0,
		ReplyNoEidEnabled:       false,
		ReplyBotAbnormalEnabled: true,
		ReplyBlurryEnabled:      false,
		SupportAccounts:         []string{},
		QueryBots:               []string{},
		TestReplyFrom:           []string{},
		SourceAskBot:            "AtmPayAdminBot",
		PolicyVersion:           1,
	}
}
