// 应用入口：Pinia → Router（含鉴权守卫）→ 401 全局跳转 → 挂载。
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { createAppRouter } from './router'
import { setUnauthorizedHandler } from './api/http'
import { useAuthStore } from './stores/auth'
// 显式使用 ElMessage / ElMessageBox 时需要手动引入其样式（组件按需引入不包含 JS 调用的样式）
import 'element-plus/es/components/message-box/style/css'
import './styles/index.css'

const app = createApp(App)
const pinia = createPinia()

app.use(pinia)

const router = createAppRouter(pinia)
app.use(router)

const auth = useAuthStore(pinia)
const fullPathOf = (): string => {
  const cur = router.currentRoute.value
  return cur.fullPath
}

// 401：cookie 过期 → 清本地状态并跳登录（已在登录页或请求本身豁免时不重复跳）
setUnauthorizedHandler(() => {
  const current = fullPathOf()
  auth.clear()
  if (current.startsWith('/login')) return
  void router.replace({ path: '/login', query: { redirect: current } })
})

app.mount('#app')
