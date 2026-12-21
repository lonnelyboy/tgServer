// 全局轻量状态：顶栏显示的紧急开关 / 在线账号（总览与系统页更新，AdminLayout 读取）
import { defineStore } from 'pinia'
import { ref } from 'vue'

export const useStatusStore = defineStore('status', () => {
  /** null = 尚未获取 */
  const killSwitch = ref<boolean | null>(null)
  const accountsOnline = ref<number | null>(null)
  const accountsTotal = ref<number | null>(null)

  function setKillSwitch(enabled: boolean | null): void {
    killSwitch.value = enabled
  }

  function setAccounts(online: number, total: number): void {
    accountsOnline.value = online
    accountsTotal.value = total
  }

  return { killSwitch, accountsOnline, accountsTotal, setKillSwitch, setAccounts }
})
