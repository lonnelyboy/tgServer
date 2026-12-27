package core

// 场景功能开关（config.json → features）。每个功能有稳定 id，可独立启停。
//
//	trx            场景 A：图/文中的 E 收款流水 → 发 /trx → 查询机器人回包裁决
//	query          场景 B：商户订单号 → 发 /query → 回包裁决
//	ask_order      仅 D 退款流水时追问订单号（通常再接 query）
//	payout_receipt 场景 C：下发成功/失败回执话术
//	rate           场景 D：汇率问答（含 /cu）
//	fee            场景 E：费率问答
//	channel        场景 F：通道状态/卡单/成功率关键词话术
//	process_self   处理本号自己发出的消息（默认关闭）
const (
	FeatureTrx           = "trx"
	FeatureQuery         = "query"
	FeatureAskOrder      = "ask_order"
	FeaturePayoutReceipt = "payout_receipt"
	FeatureRate          = "rate"
	FeatureFee           = "fee"
	FeatureChannel       = "channel"
	FeatureProcessSelf   = "process_self"
)

// FeatureIDs 全部功能 id（固定顺序，供管理 API / 文档）。
var FeatureIDs = []string{
	FeatureTrx,
	FeatureQuery,
	FeatureAskOrder,
	FeaturePayoutReceipt,
	FeatureRate,
	FeatureFee,
	FeatureChannel,
	FeatureProcessSelf,
}

// FeatureMeta 功能说明（只读元数据）。
type FeatureMeta struct {
	ID   string
	Name string
	Desc string
}

// FeatureCatalog 功能目录。
var FeatureCatalog = []FeatureMeta{
	{FeatureTrx, "TRX 流水查单", "E 收款流水 → 发 /trx → 查询机器人回包裁决"},
	{FeatureQuery, "订单号查单", "商户订单号 → 发 /query → 回包裁决"},
	{FeatureAskOrder, "追问订单号", "仅 D 退款流水时追问订单号（常接 query）"},
	{FeaturePayoutReceipt, "下发回执", "场景 C：提现/转账成功失败话术"},
	{FeatureRate, "汇率", "场景 D：汇率问答（含 /cu）"},
	{FeatureFee, "费率", "场景 E：费率问答"},
	{FeatureChannel, "通道话术", "场景 F：通道状态/卡单/成功率关键词"},
	{FeatureProcessSelf, "处理自己的发送消息", "打开后，本号发出的消息也会进入业务处理；默认关闭"},
}

// FeatureFlags 场景包功能开关。
type FeatureFlags struct {
	Trx           bool
	Query         bool
	AskOrder      bool
	PayoutReceipt bool
	Rate          bool
	Fee           bool
	Channel       bool
	ProcessSelf   bool
}

// FeaturesTrxOnly 当前落地默认：只跑 TRX。
func FeaturesTrxOnly() FeatureFlags {
	return FeatureFlags{Trx: true}
}

// FeaturesAllOn 单测 / 全量联调用。
func FeaturesAllOn() FeatureFlags {
	return FeatureFlags{
		Trx:           true,
		Query:         true,
		AskOrder:      true,
		PayoutReceipt: true,
		Rate:          true,
		Fee:           true,
		Channel:       true,
		ProcessSelf:   true,
	}
}

// Enabled 按功能 id 查询；未知 id 视为关闭。
func (f FeatureFlags) Enabled(id string) bool {
	switch id {
	case FeatureTrx:
		return f.Trx
	case FeatureQuery:
		return f.Query
	case FeatureAskOrder:
		return f.AskOrder
	case FeaturePayoutReceipt:
		return f.PayoutReceipt
	case FeatureRate:
		return f.Rate
	case FeatureFee:
		return f.Fee
	case FeatureChannel:
		return f.Channel
	case FeatureProcessSelf:
		return f.ProcessSelf
	default:
		return false
	}
}

// Map 导出为 id→enabled。
func (f FeatureFlags) Map() map[string]bool {
	return map[string]bool{
		FeatureTrx:           f.Trx,
		FeatureQuery:         f.Query,
		FeatureAskOrder:      f.AskOrder,
		FeaturePayoutReceipt: f.PayoutReceipt,
		FeatureRate:          f.Rate,
		FeatureFee:           f.Fee,
		FeatureChannel:       f.Channel,
		FeatureProcessSelf:   f.ProcessSelf,
	}
}

// ApplyMap 用部分更新覆盖开关；未知 key 返回 false。
func (f *FeatureFlags) ApplyMap(patch map[string]bool) (ok bool, unknown string) {
	for k, v := range patch {
		switch k {
		case FeatureTrx:
			f.Trx = v
		case FeatureQuery:
			f.Query = v
		case FeatureAskOrder:
			f.AskOrder = v
		case FeaturePayoutReceipt:
			f.PayoutReceipt = v
		case FeatureRate:
			f.Rate = v
		case FeatureFee:
			f.Fee = v
		case FeatureChannel:
			f.Channel = v
		case FeatureProcessSelf:
			f.ProcessSelf = v
		default:
			return false, k
		}
	}
	return true, ""
}
