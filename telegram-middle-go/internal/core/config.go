// Package core 存放纯函数业务规则（订单号/流水号识别、回包解析、表达式、裁决表、护栏等）。
//
// M0 阶段只声明场景包配置所需的数据类型（对应 TS core/orderNo.ts、eid.ts、replyParser.ts、
// quickIntent.ts 里的 *Config 接口）；各解析/裁决函数在 M1 迁移。
package core

// OrderNoConfig 订单号识别配置（config.json → order_no）。
type OrderNoConfig struct {
	WhitelistPrefixes []string
	NumericRegex      string
	MinLen            int
	MaxLen            int
	ExcludeRegex      []string
}

// EidConfig 流水号（EID/D 号）识别配置（config.json → eid）。
type EidConfig struct {
	Length               int
	NoJoinIfFirstLineGte int
	MaxLines             int
	ConflictEditDistance int
	MatchTolerance       int
}

// ReplyFieldLabels 机器人回包里的字段标签（config.json → text）。
type ReplyFieldLabels struct {
	Merchant      []string
	BankFlow      []string
	Status        string
	OrderType     string
	FailureReason string
}

// ReplyParserConfig 回包解析配置。
type ReplyParserConfig struct {
	NotFoundKeywords     []string
	IntermediateKeywords []string
	PayoutKeywords       []string
	CollectKeywords      []string
	FieldLabels          ReplyFieldLabels
}

// QuickCommands 快速指令（config.json → quick.commands）。
type QuickCommands struct {
	Trx   string
	Query string
	Cu    string
}

// ChannelGroupConfig 通道问题关键词组（config.json → quick.channel_groups[]）。
type ChannelGroupConfig struct {
	GroupKey    string
	Name        string
	Priority    int
	Keywords    []string
	Presets     []string
	ActiveReply string
}

// QuickConfig C~F 快速场景配置（config.json → quick）。
type QuickConfig struct {
	Commands              QuickCommands
	VipKeywords           []string
	RateKeywords          []string
	FeeKeywords           []string
	PayoutSuccessKeywords []string
	PayoutFailureKeywords []string
	ChannelGroups         []ChannelGroupConfig
}
