// 生成 fixtures/parity/cases.json（纯函数对拍用例）。用法：node fixtures/parity/gen-cases.mjs
import fs from 'node:fs';
import path from 'node:path';

const E = 'E18236120202612150438s145daaa6f8';
const D = 'D18236120202612150438s145daaa6f8';
const cases = [];
const add = (kind, name, input) => cases.push({ name: `${kind}/${name}`, kind, input });

// ================= decision =================
const decision = [
  ['R01 仅D号先要订单号', { source: 'RefundAskOrderNumber' }],
  ['R02 已退款', { reply: { kind: 'REFUNDED' } }],
  ['R03 未知+异常话术开', { reply: { kind: 'UNKNOWN' } }],
  ['R03 未知+异常话术关', { reply: { kind: 'UNKNOWN' }, cfg: { replyBotAbnormalEnabled: false } }],
  ['R04 双号未找到', { source: 'BothFlows', reply: { kind: 'NOT_FOUND' } }],
  ['R05a 未找到+图不自信+模糊话术开', { reply: { kind: 'NOT_FOUND' }, imageConfident: false, cfg: { replyBlurryEnabled: true } }],
  ['R05b 未找到+图不自信+模糊话术关', { reply: { kind: 'NOT_FOUND' }, imageConfident: false, cfg: { replyBlurryEnabled: false } }],
  ['R05c 未找到', { reply: { kind: 'NOT_FOUND' } }],
  ['R06 双号失败', { source: 'BothFlows', reply: { kind: 'FAILED' } }],
  ['R07 待处理代收', { reply: { kind: 'PENDING' }, orderType: 'COLLECT' }],
  ['R08 失败', { reply: { kind: 'FAILED' } }],
  ['R08 待处理代付', { reply: { kind: 'PENDING' }, orderType: 'PAYOUT' }],
  ['R09a 双号已找到回调成功', { source: 'BothFlows', reply: { kind: 'FOUND', callbackOk: true } }],
  ['R09b 双号已找到未回调', { source: 'BothFlows', reply: { kind: 'FOUND', callbackOk: false } }],
  ['R10-0 订单号+类型未知', { source: 'OrderNumber', orderType: 'UNKNOWN' }],
  ['R10a 订单号+仅D+代付', { source: 'OrderNumber', imageState: 'ONLY_D', orderType: 'PAYOUT' }],
  ['R10b 订单号+仅D+代收', { source: 'OrderNumber', imageState: 'ONLY_D', orderType: 'COLLECT' }],
  ['R10c 订单号+无图+代付', { source: 'OrderNumber', imageState: 'NONE', orderType: 'PAYOUT' }],
  ['R10d 订单号+不可读图+代收+有流水', { source: 'OrderNumber', imageState: 'UNREADABLE', orderType: 'COLLECT', reply: { bankFlow: E } }],
  ['R10e 订单号+无图+代收+无流水', { source: 'OrderNumber', imageState: 'NONE', orderType: 'COLLECT' }],
  ['R10f 订单号+有E图+代付', { source: 'OrderNumber', imageState: 'HAS_E', orderType: 'PAYOUT' }],
  ['R10g 订单号+有E图+代收+无流水', { source: 'OrderNumber', imageState: 'HAS_E', orderType: 'COLLECT' }],
  ['R10h1 一致', { source: 'OrderNumber', imageState: 'HAS_E', orderType: 'COLLECT', eidMatch: 'MATCH', reply: { bankFlow: E } }],
  ['R10h2 自信不一致', { source: 'OrderNumber', imageState: 'HAS_E', orderType: 'COLLECT', eidMatch: 'MISMATCH_CONFIDENT', reply: { bankFlow: E } }],
  ['R10h3 不自信不一致', { source: 'OrderNumber', imageState: 'HAS_E', orderType: 'COLLECT', eidMatch: 'MISMATCH_UNSURE', reply: { bankFlow: E } }],
  ['R11-0 补单号+类型未知', { source: 'RefundQuestion', orderType: 'UNKNOWN' }],
  ['R11a 补单号+代付', { source: 'RefundQuestion', orderType: 'PAYOUT' }],
  ['R11b 补单号+代收', { source: 'RefundQuestion', orderType: 'COLLECT' }],
  ['R12a /trx 有商户单号', { source: 'BankFlow', reply: { merchantOrderNo: '408411304269713408' } }],
  ['R12b /trx 有银行流水', { source: 'BankFlow', reply: { bankFlow: E } }],
  ['R12c /trx 两字段皆空+异常话术开', { source: 'BankFlow' }],
  ['R12c /trx 两字段皆空+异常话术关', { source: 'BankFlow', cfg: { replyBotAbnormalEnabled: false } }],
  ['DEFAULT 无规则命中', {}],
  ['R03 未知+回调成功=真 仍未知', { reply: { kind: 'UNKNOWN', callbackOk: true } }],
  ['R05a 未找到+不自信+模糊话术开+有流水', { reply: { kind: 'NOT_FOUND', bankFlow: E }, imageConfident: false, cfg: { replyBlurryEnabled: true } }],
  ['R12a 商户单号+bankFlow 双字段', { source: 'BankFlow', reply: { bankFlow: E, merchantOrderNo: '408411304269713408' } }],
];
for (const [name, input] of decision) add('decision', name, input);

// ================= reply_parse =================
const replies = [
  ['FOUND+回调成功+代收', '商户单号：TX12345678\n银行流水：E18236120202612150438s145daaa6f8\n订单状态：回调成功\n订单类型：代收'],
  ['REFUNDED优先+剥离括号', '订单状态：REFUNDED [退款成功]\n订单类型：代付\n银行流水：-'],
  ['FAILED不误触发PENDING', '订单状态：FAILED\n失败原因：PENDING 超时\n订单类型：代收'],
  ['PENDING+代付', '订单状态：PENDING\n订单类型：代付'],
  ['NOT_FOUND关键词', '未找到该订单'],
  ['自相矛盾notFound+字段', '未查询到该订单\n商户单号：TX12345678'],
  ['中间态请稍候', '请稍候，正在查询…'],
  ['中间态获取失败', '获取失败，请重试'],
  ['值在下一行', '订单状态:\n回调成功\n订单类型:\n代收\n商户单号:\nTX12345678'],
  ['横线或提示词为空', '商户单号：- \n银行流水：未回传\n订单状态：FOUND'],
  ['普通消息无信号', '你好，这是一条普通消息'],
  ['订单类型未知', '订单状态：PENDING\n订单类型：其他'],
  ['全角字母数字NFKC', '订单状态：ＰＥＮＤＩＮＧ\n订单类型：代付'],
  ['商户订单号别名+失败原因', '商户订单号：TX87654321\n银行流水号：E18236120202612150438s145daaa6f8\n订单状态：FAILED\n失败原因：余额不足'],
  ['冒号后换行遇到下一个字段', '商户单号：\n订单状态：FOUND'],
  ['CRLF换行', '订单状态：FOUND\r\n订单类型：代收\r\n商户单号：TX11112222'],
  ['括号备注命中但仍可取其他字段', '商户单号：[备注] TX12345678\n银行流水：[未回传]\n订单状态：FOUND'],
  ['空文本', ''],
  ['多行失败原因在次行', '订单状态：FAILED\n失败原因：\n余额不足\n订单类型：代付'],
  ['回调成功英文状态', '订单状态：CALLBACK OK 回调成功\n订单类型：代收'],
  ['状态全角冒号', '订单状态：PENDING\n订单类型：代付\n商户单号：TX12345678'],
  ['值前导冒号', '订单状态：：回调成功\n订单类型：代收'],
  ['订单状态带空格', '订单状态 : FOUND\n订单类型\t: 代付'],
];
for (const [name, text] of replies) add('reply_parse', name, { text });

// ================= order_no =================
const orderTexts = [
  ['标签优先', 'TX12345678 请查一下 订单号：THRP87654321'],
  ['全角冒号', '订单号：TX12345678'],
  ['手机号', '电话 5511987654321 请回电'],
  ['CPF', 'CPF 12345678901'],
  ['CNPJ', 'CNPJ 12345678000199'],
  ['纯数字金额', '金额 123456789'],
  ['钱包地址', 'UQAbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCdEfGhIjKl'],
  ['0x地址', '0x1234567890abcdef1234567890abcdef12345678'],
  ['PIX流水', 'E18236120202612150438s145daaa6f8'],
  ['平台前缀', 'PO_12345678 P_12345678'],
  ['pay前缀', 'pay_abc12345'],
  ['无数字token', 'TXabcdefgh'],
  ['21位纯数字', '这个图片对应的单号 210880125020484498137'],
  ['21位纯数字单独', '210503325050058423826'],
  ['THRP长单号', 'THRP1789262387856606001783317'],
  ['忽略大小写去重', 'TX1234abcd tx1234ABCD TX1234abcd'],
  ['多候选', 'TX12345678 THRP87654321'],
  ['全角订单号', '订单号：ＴＸ１２３４５６７８'],
  ['商户订单号标签', '商户订单号：FO99887766'],
  ['商户单号标签+逗号', '商户单号:THRP12345678，谢谢'],
];
for (const [name, text] of orderTexts) add('order_no', name, { text });
add('order_no', 'exists-命中', { text: '请查 订单号：tx12345678 谢谢', orderNo: 'TX12345678' });
add('order_no', 'exists-未命中', { text: '请查 订单号：TX12345678', orderNo: 'TX99999999' });
add('order_no', 'exists-手机号', { text: '电话 5511987654321', orderNo: '5511987654321' });
add('order_no', 'exists-全角原文', { text: '订单号：ＴＸ１２３４５６７８', orderNo: 'TX12345678' });
add('order_no', 'tokens合法性', {
  text: '',
  tokens: ['TX12345', 'TX12345678', 'TX 12345678', '/query12345', '210880125020484498137', 'THRP1789262387856606001783317', 'pay_abc12345', 'TXabcdefgh', '5511987654321', '12345678901', 'PO_12345678', 'E18236120202612150438s145daaa6f8', '0x1234567890abcdef1234567890abcdef12345678', 'UQAbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCdEfGhIjKl'],
});

// ================= eid =================
const eidVals = [
  ['合法E', E], ['合法D', D], ['短31', E.slice(0, 31)], ['前缀X', 'X' + E.slice(1)],
  ['月13', 'E18236120202613150438s145daaa6f8'], ['时24', 'E18236120202612152438s145daaa6f8'],
  ['年2019', 'E18236120201912150438s145daaa6f8'], ['分60', 'E18236120202612150460s145daaa6f8'],
  ['日00', 'E18236120202612000438s145daaa6f8'], ['年2100', 'E18236120210012150438s145daaa6f8'],
  ['小写d', 'd18236120202612150438s145daaa6f8'], ['空串', ''], ['超长33', E + 'a'],
  ['机构号含横线', 'E18236-20202612150438s145daaa6f8'],
];
for (const [name, value] of eidVals) add('eid_validate', name, { value });

const eidFindTexts = [
  ['两个', `银行流水 ${E} 退款 ${D}`], ['前后字母数字', `X${E}Y`], ['短串', 'E123'],
  ['中文相邻', `流水：${E}，请查`], ['无效时间字段', 'E18236120202613150438s145daaa6f8'],
  ['两个紧邻', `${E}${D}`], ['前面下划线', `_${E}`], ['前面短横', `-${E}-`],
  ['D后面跟数字', `${D}9`], ['重复出现', `${E} ${E}`], ['小写e', 'e' + E.slice(1)],
];
for (const [name, text] of eidFindTexts) add('eid_find', name, { text });

const eidDist = [
  ['相同', E, E], ['s折叠为5', E, E.replace('s145daaa', '5145daaa')], ['s改为7', E, E.replace('s145daaa', '7145daaa')],
  ['E与D', E, D], ['O0Il1', 'O0Il1', '00111'], ['abc空', 'abc', ''], ['空abc', '', 'abc'],
  ['kitten', 'kitten', 'sitting'], ['空空', '', ''], ['全形近', 'O0Il1|ZzSsGgBb', '0011122555668'],
];
for (const [name, a, b] of eidDist) add('eid_distance', name, { a, b });

const eidConflict = [
  ['近似1', [E, E.slice(0, 31) + '9']], ['远3', [E, 'E99999920202612150438s145daaa6f8']],
  ['E与D', [E, D]], ['相同', [E, E]], ['空', []],
  ['远3+近似', [E, 'E99999920202612150438s145daaa6f8', E.slice(0, 31) + '9']],
];
for (const [name, eids] of eidConflict) add('eid_conflict', name, { eids });

const diff3 = E.slice(0, 28) + 'abc';
const eidMatch = [
  ['相同', E, E, true], ['diff3自信', E, diff3, true], ['diff3不自信', E, diff3, false],
  ['空图号', '', E, true], ['空流水', E, '', false], ['折叠后一致', E.replace('s145daaa', '5145daaa'), E, true],
  ['边界2位差', E, E.replace('s145daaa6f8', '7145daaa6f9'), true],
  ['边界3位差', E, E.replace('s145daaa6f8', '7145daaa6f7'), true],
];
for (const [name, imageEid, botBankFlow, imageConfident] of eidMatch) add('eid_match', name, { imageEid, botBankFlow, imageConfident });

const eidJoin = [
  ['首行30-32位', 30, 32], ['首行29-32位', 29, 32], ['首行31-32位', 31, 32], ['首行32-32位', 32, 32],
  ['首行null-32位', null, 32], ['首行10-12位', 10, 12], ['首行31-31位', 31, 31], ['首行30-30位', 30, 30], ['首行0-32位', 0, 32],
];
for (const [name, firstLineLen, eidLength] of eidJoin) add('eid_join', name, { firstLineLen, eidLength });

// ================= quick_intent =================
const qi = [
  ['下发汇率多少', false], ['vip汇率多少', false], ['汇率多少', true], ['VIP 汇率是多少?', false],
  ['费率多少', false], ['费率更新', false], ['现在的价格是多少？', false], ['当前费率', false], ['费率有变化吗', false],
  ['银行有波动吗？', false], ['通道正常吗？', false], ['通道是否正常？', false], ['还在波动吗', false], ['正常了吗', false], ['通道 正常么？', false],
  ['卡单了', false], ['代付卡单怎么时候给解决', false], ['那么久么', false], ['这一笔什么情况', false], ['这笔看下能出吗', false],
  ['加急下', false], ['卡很久了', false], ['代付正常吗', false], ['出不了就退回', false], ['可以帮取消吗', false],
  ['代付卡单的加急处理下', false], ['代付卡单先处理下', false],
  ['成功率麻烦都优化一下', false], ['成功率很低', false], ['成功率', false], ['代收成功率很低', false], ['优化下', false], ['充值成功率很低', false],
  ['你好', false], ['今天天气不错', false], ['', false], ['代付正常吗', true], ['费率多少 vip', false],
];
for (const [text, vipGroup] of qi) add('quick_intent', `${text || '空'}#${vipGroup ? 'vip群' : '普通'}`, { text, vipGroup });

const normTexts = ['通道 正常么？', 'VIP 汇率是多少?', 'ＵＳＤＴ　价格！', 'a\tb\nc。d', '（测试）【通道】「正常」《完毕》', '你好～世界', '  ', '“引号”‘单引’', 'a-b_c'];
for (const text of normTexts) add('normalize_match', JSON.stringify(text), { text });

// ================= guardrails =================
const P = 'pix_receipt';
const gi = [
  ['query_order 合法', { extraction: { doc_type: P, intent: 'query_order', order_no: 'TX12345678' }, userText: '订单号：TX12345678 帮忙查下' }],
  ['query_order 幻觉', { extraction: { doc_type: P, intent: 'query_order', order_no: 'TX99999999' }, userText: '订单号：TX12345678' }],
  ['query_order 手机号', { extraction: { doc_type: P, intent: 'query_order', order_no: '5511987654321' }, userText: '电话 5511987654321' }],
  ['query_order 含空白被trim', { extraction: { doc_type: P, intent: 'query_order', order_no: '  TX12345678  ' }, userText: 'TX12345678' }],
  ['query_order 全角原文', { extraction: { doc_type: P, intent: 'query_order', order_no: 'TX12345678' }, userText: '订单号：ＴＸ１２３４５６７８' }],
  ['query_trx 合法E', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 32 }],
  ['query_trx 仅D纠偏', { extraction: { doc_type: P, intent: 'query_trx', refund_eid: D }, ocrLineLen: 32 }],
  ['query_trx E123非法', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: 'E123' } }],
  ['query_trx E位给了D号', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: D } }],
  ['query_trx D位给了E号', { extraction: { doc_type: P, intent: 'query_trx', refund_eid: E } }],
  ['折行铁律 首行30', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 30 }],
  ['折行铁律 首行31', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 31 }],
  ['折行铁律 首行29', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 29 }],
  ['OCR远', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 32, ocrCandidateEid: 'E99999920202612150438s145daaa6f8' }],
  ['OCR形近折叠', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 32, ocrCandidateEid: E.replace('s145daaa', '5145daaa') }],
  ['OCR候选非法不拦', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 32, ocrCandidateEid: 'E123' }],
  ['OCR边界2位差', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 32, ocrCandidateEid: E.replace('s145daaa6f8', '7145daaa6f9') }],
  ['OCR边界3位差', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 32, ocrCandidateEid: E.replace('s145daaa6f8', '7145daaa6f7') }],
  ['OCR候选与D号比对', { extraction: { doc_type: P, intent: 'query_trx', refund_eid: D }, ocrLineLen: 32, ocrCandidateEid: D.replace('s145daaa', '5145daaa') }],
  ['枚举doc_type非法', { extraction: { doc_type: 'weird', intent: 'query_order', order_no: 'TX12345678' }, userText: 'TX12345678' }],
  ['枚举intent非法', { extraction: { doc_type: P, intent: 'bogus' }, userText: '' }],
  ['空抽取', { extraction: {}, userText: '' }],
  ['human无违规', { extraction: { doc_type: P, intent: 'human' }, userText: '' }],
  ['skip无违规', { extraction: { doc_type: 'text_only', intent: 'skip', uncertain_reason: 'no_order' }, userText: '今天天气不错' }],
  ['payment非法+refund有效D纠偏', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: 'E123', refund_eid: D }, ocrLineLen: 32 }],
  ['payment与refund都有效', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E, refund_eid: D }, ocrLineLen: 32 }],
  ['ocrLineLen null + EID', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: null }],
  ['ocrCandidateEid null', { extraction: { doc_type: P, intent: 'query_trx', payment_eid: E }, ocrLineLen: 32, ocrCandidateEid: null }],
  ['intent带空白', { extraction: { doc_type: P, intent: ' query_order ', order_no: 'TX12345678' }, userText: 'TX12345678' }],
];
for (const [name, input] of gi) add('guardrails', name, input);

// ================= payout_receipt =================
const prSuccess = `提现/转账申请成功
商户名称：van
商户编号：11427
转账类型：USDT 转账
订单金额：28,025.00 (BRL)
可用余额：12,345.67 (BRL)
申请时间：2026-12-17 10:23:45
提现账户：TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE`;
const prFailure = `提现/转账申请失败
商户名称：van
商户编号：11427
转账类型：USDT 转账
订单金额：28,025.00 (BRL)
原因：U地址未备案
申请时间：2026-12-17 10:23:45`;
const pr = [
  ['成功回执', prSuccess], ['失败回执', prFailure], ['全角冒号原因', '提现/转账申请失败\n原因：余额不足'],
  ['占位横线', '提现/转账申请失败\n原因：-\n商户名称：van'], ['无关文本1', '你好，在吗'], ['无关文本2', '订单号：TX12345678 帮忙查一下'],
  ['仅标题失败', '提现/转账申请失败'], ['成功优先于失败', '提现/转账申请成功\n提现/转账申请失败\n原因：x'],
  ['全角数字NFKC', '提现/转账申请失败\n原因：余额不足\n订单金额：１２３.００'], ['未知标签忽略', '提现/转账申请失败\n原因：限额\n随便字段：abc'],
  ['重复标签取首个', '提现/转账申请失败\n原因：第一个\n原因：第二个'], ['CRLF', '提现/转账申请失败\r\n原因：余额不足'],
];
for (const [name, text] of pr) add('payout_receipt', name, { text });

// ================= cu_rate =================
const cu = [
  ['标准样例', 'USDT价格\n今日雷亚尔（BRL）下发 USDT价格：5.605\n以上报价仅供参考'],
  ['下发无空格', '下发USDT价格: 5.603'], ['下发空格变体', '下发 USDT 价格：5.6'], ['通用模式', 'USDT价格：5.61'],
  ['查询失败', '查询失败，请稍后再试'], ['空串', ''], ['占位横线', 'USDT价格：--'], ['两条取首个', '今日雷亚尔（BRL）下发 USDT价格：5.605\nUSDT价格：5.7'],
  ['小写usdt', 'usdt价格：5.5'], ['四位小数', '下发usdt 价格:5.6050'], ['全角冒号数字', '下发USDT价格：５.６０５'], ['只有整数', 'USDT价格：6'],
];
for (const [name, text] of cu) add('cu_rate', name, { text });

// ================= render / format_percent =================
const rn = [
  ['费率数字', '代收{collect}% 代付{payout}%', { collect: 3.2, payout: 1 }],
  ['费率字符串', '代收{collect}% 代付{payout}%', { collect: '3', payout: '1' }],
  ['原因', '原因：{reason}', { reason: 'U地址未备案' }],
  ['缺变量保持原样', '原因：{reason}', {}],
  ['变量null保持原样', '原因：{reason}', { reason: null }],
  ['同变量两次', '原因：{reason} {reason}', { reason: 'A' }],
  ['bank_flow', '{bank_flow}', { bank_flow: 'E123' }],
  ['汇率', '今日雷亚尔（BRL）下发 USDT价格：{rate}', { rate: '5.603' }],
  ['未知占位符', '{unknown_key}-{a1_b}', { a1_b: 'x' }],
  ['非法占位符不替换', 'no placeholders {} {a-b} {中文}', { '中文': 'x' }],
  ['无占位符', '没有占位符', { a: 'x' }],
  ['空模板', '', { a: 'x' }],
  ['布尔变量', '{flag}', { flag: true }],
];
for (const [name, template, vars] of rn) add('render', name, { template, vars });

for (const v of [3.2, 3, 0.95, 0, 10, 3.05, 0.1, 100.5, 1234567.89, 0.30000000000000004, 5.605, 5.603]) {
  add('format_percent', String(v), { value: v });
}

// ================= state =================
const st = [
  ['NEW', 'DEBOUNCE_START'], ['DEBOUNCING', 'START_L1'], ['L1_PROCESSING', 'TO_L2'], ['L2_QUEUED', 'L2_START'],
  ['L2_PROCESSING', 'TO_CMD'], ['CMD_PENDING', 'CMD_SENT'], ['WAITING_BOT_REPLY', 'REPLY_CAPTURED'], ['DECIDING', 'DECIDED_REPLY'],
  ['AWAITING_ORDER_NO', 'ORDER_PROVIDED'], ['AWAITING_ORDER_NO', 'TIMEOUT_HUMAN'], ['WAITING_BOT_REPLY', 'TIMEOUT'], ['WAITING_BOT_REPLY', 'TIMEOUT_HUMAN'],
  ['HUMAN', 'TICKET_RESOLVED'], ['REPLIED', 'START_L1'], ['NEW', 'CMD_SENT'], ['HUMAN', 'CMD_SENT'], ['DECIDING', 'DECIDING'],
  ['FAILED', 'TICKET_RESOLVED'], ['NEW', 'L0_SKIP'], ['L2_PROCESSING', 'L2_REQUEUE'], ['CMD_PENDING', 'CMD_FAILED'], ['DECIDING', 'DECIDED_ASK'],
  ['DECIDING', 'DECIDED_HUMAN'], ['UNKNOWN_STATE', 'START_L1'], ['NEW', 'UNKNOWN_EVENT'], ['DEBOUNCING', 'TO_HUMAN'], ['L2_QUEUED', 'TO_HUMAN'],
  ['L2_PROCESSING', 'TO_ASK_ORDER'], ['WAITING_BOT_REPLY', 'TO_SKIP'], ['AWAITING_ORDER_NO', 'TO_SKIP'], ['CMD_PENDING', 'TO_SKIP'],
];
for (const [from, event] of st) add('state', `${from}--${event}`, { from, event });

// ================= expr =================
const exCases = [
  ["source == 'OrderNumber'", { source: 'OrderNumber' }],
  ["source == 'OrderNumber'", { source: 'BothFlows' }],
  ["source != 'BothFlows'", { source: 'OrderNumber' }],
  ["source == \"OrderNumber\"", { source: 'OrderNumber' }],
  ["reply.kind == 'FOUND' and cfg.reply_bot_abnormal_enabled == false", { reply: { kind: 'FOUND' }, cfg: { reply_bot_abnormal_enabled: false } }],
  ["source in ('OrderNumber', 'BothFlows')", { source: 'BothFlows' }],
  ["source in ('OrderNumber', 'BothFlows')", { source: 'BankFlow' }],
  ["source in ('OrderNumber')", { source: 'OrderNumber' }],
  ["not (order_type == 'PAYOUT' or image_state == 'HAS_E')", { order_type: 'COLLECT', image_state: 'NONE' }],
  ["eid_match == 'NA' or eid_match == 'MATCH'", { eid_match: 'NA' }],
  ['image_confident', { image_confident: false }],
  ['image_confident', { image_confident: true }],
  ['reply.callback_ok == true', { reply: { callback_ok: true } }],
  ["missing.path == 'x'", {}],
  ["missing.path != 'x'", {}],
  ['reply.kind', { reply: { kind: 'FOUND' } }],
  ['reply.bank_flow', { reply: { bank_flow: '' } }],
  ['count == 3', { count: 3 }],
  ['count == 3.0', { count: 3 }],
  ["count == '3'", { count: 3 }],
  ['true or false', {}],
  ['not false', {}],
  ["((source == 'A') or (source == 'B')) and not (kind == 'X')", { source: 'B', kind: 'Y' }],
  ['a.b.c == 1', { a: { b: { c: 1 } } }],
  ['a.b.c == 1', { a: { b: 5 } }],
  ["source == '订单号'", { source: '订单号' }],
  ["x in (1, 2, 3)", { x: 2 }],
  ["x in (1, 2, 3)", { x: 4 }],
  ["x in ()", { x: 1 }],
  ["reply in (reply)", { reply: { kind: 'FOUND' } }],
  ['a == b == c', { a: 1 }],
  ['', {}],
  ['   ', {}],
  ["source == 'x", {}],
  ["source = 'x'", {}],
  ["source == 'x' extra", {}],
  ["(source == 'x'", {}],
  ["source == 'x')", {}],
  ["source in 'x'", {}],
  ["source in ('a', 'b'", {}],
  ["source in (1, )", {}],
  ["source == 'x' and", {}],
  ['and source', {}],
  ["source ~ 'x'", {}],
  ["source == 'x' and or source", {}],
  ['source.bad == 1', { source: 'OrderNumber' }],
];
exCases.forEach(([expr, env], i) => add('expr', `${i}-${expr || '空'}`, { expr, env }));

const out = path.join(import.meta.dirname, 'cases.json');
fs.writeFileSync(out, JSON.stringify({ version: 1, cases }, null, 1) + '\n', 'utf8');
const kinds = {};
for (const c of cases) kinds[c.kind] = (kinds[c.kind] ?? 0) + 1;
console.log('cases:', cases.length, kinds);
