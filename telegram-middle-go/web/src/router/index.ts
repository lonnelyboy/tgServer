// 路由表（docs/05 §2 信息架构、§4）：history 模式，base '/admin/'。
import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import type { Pinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import { createAuthGuard } from './guard'

export const routes: RouteRecordRaw[] = [
  {
    path: '/login',
    name: 'login',
    component: () => import('@/views/Login.vue'),
    meta: { public: true, title: '登录' },
  },
  {
    path: '/',
    component: () => import('@/layouts/AdminLayout.vue'),
    redirect: '/dashboard',
    children: [
      {
        path: 'dashboard',
        name: 'dashboard',
        component: () => import('@/views/Dashboard.vue'),
        meta: { title: '总览' },
      },
      {
        path: 'groups',
        name: 'groups',
        component: () => import('@/views/Groups.vue'),
        meta: { title: '群管理' },
      },
      {
        path: 'logs',
        name: 'logs',
        component: () => import('@/views/Logs.vue'),
        meta: { title: '消息日志' },
      },
      {
        path: 'outbound',
        name: 'outbound',
        component: () => import('@/views/Outbound.vue'),
        meta: { title: '下行队列' },
      },
      {
        path: 'features',
        name: 'features',
        component: () => import('@/views/Features.vue'),
        meta: { title: '功能开关' },
      },
      {
        path: 'accounts',
        name: 'accounts',
        component: () => import('@/views/Accounts.vue'),
        meta: { title: '账号管理' },
      },
      {
        path: 'inbox',
        name: 'inbox',
        component: () => import('@/views/Inbox.vue'),
        meta: { title: '会话' },
      },
      {
        path: 'settings',
        name: 'settings',
        redirect: '/settings/rates',
        component: () => import('@/views/settings/SettingsLayout.vue'),
        meta: { title: '配置中心' },
        children: [
          {
            path: 'rates',
            name: 'settings-rates',
            component: () => import('@/views/settings/Rates.vue'),
            meta: { title: '汇率' },
          },
          {
            path: 'fees',
            name: 'settings-fees',
            component: () => import('@/views/settings/Fees.vue'),
            meta: { title: '费率' },
          },
          {
            path: 'vip-groups',
            name: 'settings-vip-groups',
            component: () => import('@/views/settings/VipGroups.vue'),
            meta: { title: 'VIP 群' },
          },
          {
            path: 'keyword-groups',
            name: 'settings-keyword-groups',
            component: () => import('@/views/settings/KeywordGroups.vue'),
            meta: { title: '通道关键词' },
          },
          {
            path: 'templates',
            name: 'settings-templates',
            component: () => import('@/views/settings/Templates.vue'),
            meta: { title: '话术模板' },
          },
        ],
      },
      {
        path: 'tickets',
        name: 'tickets',
        component: () => import('@/views/Tickets.vue'),
        meta: { title: '工单' },
      },
      {
        path: 'audit',
        name: 'audit',
        component: () => import('@/views/Audit.vue'),
        meta: { title: '审计' },
      },
      {
        path: 'system',
        name: 'system',
        component: () => import('@/views/System.vue'),
        meta: { title: '系统' },
      },
    ],
  },
  {
    path: '/:pathMatch(.*)*',
    redirect: '/dashboard',
  },
]

export function createAppRouter(pinia?: Pinia) {
  const router = createRouter({
    history: createWebHistory('/admin/'),
    routes,
  })
  // 守卫里使用 store 必须显式传 pinia（守卫在 setup 之外执行）
  router.beforeEach(createAuthGuard(useAuthStore(pinia)))
  router.afterEach((to) => {
    const title = to.meta.title
    document.title = title ? `${title} - OpsBot` : 'OpsBot 管理'
  })
  return router
}
