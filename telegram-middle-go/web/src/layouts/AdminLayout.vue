<script setup lang="ts">
// 后台骨架（docs/05 §2/§4）：侧边菜单 + 顶栏（紧急开关徽标 / 在线账号 / 当前时间 / 退出）+ router-view。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import {
  ChatLineRound,
  Guide,
  List,
  Odometer,
  Setting,
  Switch,
  Tickets,
  Tools,
  User,
} from '@element-plus/icons-vue'
import { useAuthStore } from '@/stores/auth'
import { useStatusStore } from '@/stores/status'
import { formatTime } from '@/utils/format'
import { usePolling } from '@/composables/usePolling'
import * as adminApi from '@/api/admin'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const status = useStatusStore()

const now = ref(new Date())
let clock: ReturnType<typeof setInterval> | null = null

async function loadRuntime(): Promise<void> {
  try {
    const res = await adminApi.getRuntime()
    status.setRuntime({
      receivedPerSec: res.received_per_sec,
      processedPerSec: res.processed_per_sec,
      received10s: res.received_10s,
      processed10s: res.processed_10s,
      online: res.accounts.online,
      connected: res.accounts.connected,
      total: res.accounts.total,
      accounts: res.accounts.items ?? [],
      killSwitch: res.kill_switch?.enabled === true,
    })
  } catch {
    // 轮询失败保持上次数字
  }
}

const runtimePoller = usePolling(loadRuntime, 1000, true)

onMounted(() => {
  clock = setInterval(() => {
    now.value = new Date()
  }, 1000)
  runtimePoller.start()
})

onBeforeUnmount(() => {
  if (clock !== null) {
    clearInterval(clock)
    clock = null
  }
  runtimePoller.stop()
})

/** 菜单高亮：取路径前两段（/settings/rates → /settings/rates） */
const activeMenu = computed(() => route.path)

const killSwitchOn = computed(() => status.killSwitch === true)
const accountsText = computed(() => {
  if (status.accountsOnline === null || status.accountsTotal === null) return '—'
  const connected = status.accountsConnected ?? status.accountsOnline
  return `${connected}/${status.accountsTotal}`
})

const receivedText = computed(() => (status.receivedPerSec === null ? '—' : String(status.receivedPerSec)))
const processedText = computed(() => (status.processedPerSec === null ? '—' : String(status.processedPerSec)))

const actorText = computed(() => {
  const me = auth.me
  if (!me) return ''
  const authLabel = me.auth === 'cookie' ? 'cookie 会话' : me.auth === 'token' ? 'token' : '未配置鉴权'
  return `${me.actor}（${authLabel}）`
})

async function onLogout(): Promise<void> {
  try {
    await ElMessageBox.confirm('确定退出登录？', '退出', {
      confirmButtonText: '退出',
      cancelButtonText: '取消',
      type: 'warning',
    })
  } catch {
    return
  }
  await auth.logout()
  await router.replace({ path: '/login' })
}
</script>

<template>
  <el-container class="layout">
    <el-aside class="layout__aside" width="208px">
      <div class="brand">
        <span class="brand__mark">OB</span>
        <div class="brand__text">
          <strong>OpsBot 管理</strong>
          <small>TRX 日常运维</small>
        </div>
      </div>

      <el-menu :default-active="activeMenu" router class="layout__menu" background-color="#1f2430" text-color="#c0c4cc"
        active-text-color="#ffffff">
        <el-menu-item index="/dashboard">
          <el-icon><Odometer /></el-icon>
          <span>总览</span>
        </el-menu-item>
        <el-menu-item index="/features">
          <el-icon><Switch /></el-icon>
          <span>功能开关</span>
        </el-menu-item>
        <el-menu-item index="/inbox">
          <el-icon><ChatLineRound /></el-icon>
          <span>实时消息</span>
        </el-menu-item>
        <el-menu-item index="/logic">
          <el-icon><Guide /></el-icon>
          <span>判定逻辑</span>
        </el-menu-item>
        <el-menu-item index="/accounts">
          <el-icon><User /></el-icon>
          <span>账号管理</span>
        </el-menu-item>
        <el-sub-menu index="/settings">
          <template #title>
            <el-icon><Setting /></el-icon>
            <span>更多配置</span>
          </template>
          <el-menu-item index="/settings/rates">汇率</el-menu-item>
          <el-menu-item index="/settings/fees">费率</el-menu-item>
          <el-menu-item index="/settings/vip-groups">VIP 群</el-menu-item>
          <el-menu-item index="/settings/keyword-groups">通道关键词</el-menu-item>
          <el-menu-item index="/settings/templates">话术模板</el-menu-item>
        </el-sub-menu>
        <el-menu-item index="/tickets">
          <el-icon><Tickets /></el-icon>
          <span>工单</span>
        </el-menu-item>
        <el-menu-item index="/audit">
          <el-icon><List /></el-icon>
          <span>审计</span>
        </el-menu-item>
        <el-menu-item index="/system">
          <el-icon><Tools /></el-icon>
          <span>系统</span>
        </el-menu-item>
      </el-menu>
    </el-aside>

    <el-container class="layout__body">
      <el-header class="layout__header" height="52px">
        <el-tag v-if="killSwitchOn" type="danger" effect="dark" size="small" class="header-badge">
          紧急开关已开启
        </el-tag>
        <el-tag v-else type="success" effect="plain" size="small" class="header-badge">运行中</el-tag>

        <span class="header-item">
          Telegram 连接
          <strong class="mono">{{ accountsText }}</strong>
        </span>
        <span class="header-item">
          接收
          <strong class="mono">{{ receivedText }}</strong>
          /秒
        </span>
        <span class="header-item">
          处理
          <strong class="mono">{{ processedText }}</strong>
          /秒
        </span>
        <span class="header-item mono">{{ formatTime(now) }}</span>

        <span class="spacer" />

        <span v-if="actorText" class="header-item muted">{{ actorText }}</span>
        <el-button link type="primary" @click="onLogout">退出登录</el-button>
      </el-header>

      <el-main class="layout__main">
        <router-view v-slot="{ Component }">
          <component :is="Component" />
        </router-view>
      </el-main>
    </el-container>
  </el-container>
</template>

<style scoped>
.layout {
  height: 100%;
}

.layout__aside {
  background: #1f2430;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.brand {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 14px 16px;
  border-bottom: 1px solid rgb(255 255 255 / 8%);
}

.brand__mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: 6px;
  background: var(--el-color-primary);
  color: #fff;
  font-weight: 700;
  font-size: 13px;
}

.brand__text {
  display: flex;
  flex-direction: column;
  line-height: 1.3;
  color: #e5eaf3;
}

.brand__text strong {
  font-size: 14px;
}

.brand__text small {
  color: #909399;
  font-size: 11px;
}

.layout__menu {
  border-right: none;
  flex: 1;
}

.layout__menu :deep(.el-menu-item.is-active) {
  background: var(--el-color-primary);
}

.layout__body {
  background: #f5f7fa;
  overflow: hidden;
}

.layout__header {
  display: flex;
  align-items: center;
  gap: 16px;
  background: #fff;
  border-bottom: 1px solid #ebeef5;
  padding: 0 20px;
}

.header-badge {
  margin-right: 2px;
}

.header-item {
  color: #606266;
  font-size: 13px;
}

.header-item strong {
  color: #303133;
  font-weight: 600;
}

.spacer {
  flex: 1;
}

.layout__main {
  padding: 0;
  overflow: auto;
}
</style>
