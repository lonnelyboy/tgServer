import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import ElementPlus from 'element-plus'

vi.mock('@/api/admin', () => ({
  getOverview: vi.fn().mockResolvedValue({
    accounts: { total: 3, online: 2, offline: 1 },
    outbound: { pending: 1, dispatched: 0, retry: 0, failed: 2, unacked: 1 },
    tickets: { open: 4 },
    logs_1h: [{ status: 'REPLIED', count: 10 }],
    logs_1h_total: 10,
    kill_switch: { enabled: false },
    pack: { id: 'pix', version: '1.0.0' },
    server_time: new Date().toISOString(),
  }),
  getRuntime: vi.fn().mockResolvedValue({
    received_per_sec: 2,
    processed_per_sec: 1,
    received_10s: 8,
    processed_10s: 7,
    received_total: 20,
    processed_total: 19,
    accounts: { total: 3, online: 2, connected: 2, offline: 1, items: [] },
    kill_switch: { enabled: false },
    features: { features: {}, items: [] },
    server_time: new Date().toISOString(),
  }),
  listOutbound: vi.fn().mockResolvedValue({ total: 0, items: [] }),
  listTickets: vi.fn().mockResolvedValue({ total: 0, items: [] }),
  listAccounts: vi.fn().mockResolvedValue({ accounts: [] }),
  listGroups: vi.fn().mockResolvedValue({ total: 0, items: [] }),
  listLogs: vi.fn().mockResolvedValue({ total: 0, items: [] }),
  listLiveMessages: vi.fn().mockResolvedValue({ items: [] }),
  listWatchedGroups: vi.fn().mockResolvedValue({ items: [] }),
  getFeatures: vi.fn().mockResolvedValue({ features: {}, items: [] }),
  getDebounce: vi.fn().mockResolvedValue({ seconds: 4 }),
  updateDebounce: vi.fn().mockResolvedValue({ seconds: 4 }),
  getBotReplyTimeout: vi.fn().mockResolvedValue({ seconds: 90 }),
  updateBotReplyTimeout: vi.fn().mockResolvedValue({ seconds: 90 }),
  getOpsRoles: vi.fn().mockResolvedValue({
    query_bots: [],
    support_accounts: [],
    support_nick_prefixes: ['支付运营TR-'],
  }),
  updateOpsRoles: vi.fn().mockResolvedValue({
    query_bots: [],
    support_accounts: [],
    support_nick_prefixes: ['支付运营TR-'],
  }),
  listAudit: vi.fn().mockResolvedValue({ total: 0, items: [] }),
  listReplyTemplates: vi.fn().mockResolvedValue({ templates: [], version: 1 }),
  listKeywordGroups: vi.fn().mockResolvedValue({ groups: [], version: 1 }),
  getVipGroups: vi.fn().mockResolvedValue({ chat_ids: [] }),
  getRates: vi.fn().mockResolvedValue({ version: 1 }),
  getFees: vi.fn().mockResolvedValue({ version: 1 }),
  getSettingsMeta: vi.fn().mockResolvedValue({ version: 1, updated_by: '', updated_at: '', audit: [] }),
  getHealth: vi.fn().mockResolvedValue({ ok: true, name: 'x', version: '1', pack: 'pix', kill_switch: false }),
  getMe: vi.fn().mockResolvedValue({ ok: true, actor: 'admin', auth: 'cookie' }),
}))

async function mountView(component: unknown, path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path, component: component as never },
      { path: '/logs', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(component as never, {
    global: {
      plugins: [createPinia(), router, ElementPlus],
      stubs: { RouterView: true },
    },
  })
  await new Promise((r) => setTimeout(r, 20))
  return wrapper
}

describe('页面冒烟测试', () => {
  it('总览页能渲染统计卡', async () => {
    const { default: Dashboard } = await import('@/views/Dashboard.vue')
    const wrapper = await mountView(Dashboard, '/dashboard')
    expect(wrapper.text()).toContain('总览')
    expect(wrapper.text()).toContain('Telegram 连接')
    expect(wrapper.text()).toContain('2/3')
    expect(wrapper.text()).toContain('条/秒')
    wrapper.unmount()
  })

  it('功能开关页能挂载群设置', async () => {
    const { default: Features } = await import('@/views/Features.vue')
    const wrapper = await mountView(Features, '/features')
    expect(wrapper.text()).toContain('功能开关')
    expect(wrapper.text()).toContain('群设置')
    expect(wrapper.text()).toContain('消息抖动')
    expect(wrapper.text()).toContain('等待查询机器人回包')
    expect(wrapper.text()).toContain('查询机器人与运营客服')
    expect(wrapper.text()).toContain('默认仍不处理任何消息')
    wrapper.unmount()
  })

  it('系统页 / 模板页 / 关键词页能挂载', async () => {
    for (const mod of ['@/views/System.vue', '@/views/settings/Templates.vue', '@/views/settings/KeywordGroups.vue']) {
      const { default: Comp } = await import(mod)
      const wrapper = await mountView(Comp, '/x')
      expect(wrapper.text().length).toBeGreaterThan(0)
      wrapper.unmount()
    }
  })
})
