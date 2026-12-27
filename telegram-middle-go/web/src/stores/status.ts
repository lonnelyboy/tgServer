// 全局轻量状态：顶栏显示的紧急开关 / 在线账号 / 每秒吞吐（布局与总览页共用）
import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { RuntimeAccount } from '@/types/admin'

export const useStatusStore = defineStore('status', () => {
  /** null = 尚未获取 */
  const killSwitch = ref<boolean | null>(null)
  const accountsOnline = ref<number | null>(null)
  const accountsConnected = ref<number | null>(null)
  const accountsTotal = ref<number | null>(null)
  const accountItems = ref<RuntimeAccount[]>([])
  const receivedPerSec = ref<number | null>(null)
  const processedPerSec = ref<number | null>(null)
  const received10s = ref<number | null>(null)
  const processed10s = ref<number | null>(null)

  function setKillSwitch(enabled: boolean | null): void {
    killSwitch.value = enabled
  }

  function setAccounts(online: number, total: number, connected?: number): void {
    accountsOnline.value = online
    accountsTotal.value = total
    if (connected !== undefined) accountsConnected.value = connected
  }

  function setRuntime(input: {
    receivedPerSec: number
    processedPerSec: number
    received10s: number
    processed10s: number
    online: number
    connected: number
    total: number
    accounts: RuntimeAccount[]
    killSwitch: boolean
  }): void {
    receivedPerSec.value = input.receivedPerSec
    processedPerSec.value = input.processedPerSec
    received10s.value = input.received10s
    processed10s.value = input.processed10s
    accountsOnline.value = input.online
    accountsConnected.value = input.connected
    accountsTotal.value = input.total
    accountItems.value = input.accounts
    killSwitch.value = input.killSwitch
  }

  return {
    killSwitch,
    accountsOnline,
    accountsConnected,
    accountsTotal,
    accountItems,
    receivedPerSec,
    processedPerSec,
    received10s,
    processed10s,
    setKillSwitch,
    setAccounts,
    setRuntime,
  }
})
