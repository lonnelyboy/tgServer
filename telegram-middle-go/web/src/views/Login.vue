<script setup lang="ts">
// 登录页（docs/05 §3.1）：单输入框（password，无默认值/不回显）→ POST /v1/admin/login。
// 401 → Token 不正确；429 → 尝试过于频繁；503 → 服务端未配置 ADMIN_TOKEN。
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { useAuthStore } from '@/stores/auth'
import { toApiError } from '@/api/http'
import { sanitizeRedirect } from '@/router/guard'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const token = ref('')
const loading = ref(false)
const errorText = ref('')
const passwordVisible = ref(false)

const inputRef = ref<{ focus?: () => void } | null>(null)

onMounted(() => {
  // 登录页独立于后台布局，先探测一次登录态（已登录会被路由守卫重定向）
  inputRef.value?.focus?.()
})

function describeError(err: unknown): string {
  const apiError = toApiError(err)
  if (apiError.status === 401 || apiError.code === 'unauthorized') return 'Token 不正确'
  if (apiError.status === 429 || apiError.code === 'too_many_attempts') return '尝试过于频繁，请 1 分钟后再试'
  if (apiError.status === 503 || apiError.code === 'login_disabled') return '服务端未配置 ADMIN_TOKEN'
  if (apiError.status === 0) return '无法连接服务端，请检查网络或后端是否启动'
  return apiError.message || '登录失败'
}

async function submit(): Promise<void> {
  if (loading.value) return
  const value = token.value.trim()
  if (value === '') {
    errorText.value = '请输入管理 Token'
    return
  }
  loading.value = true
  errorText.value = ''
  try {
    await auth.login(value)
    ElMessage.success('登录成功')
    token.value = ''
    await router.replace(sanitizeRedirect(route.query.redirect))
  } catch (err) {
    errorText.value = describeError(err)
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div class="login-page">
    <div class="login-card">
      <div class="login-card__head">
        <h1>客服管理后台</h1>
        <p class="muted">Telegram 客服中间服务 · PIX 业务</p>
      </div>

      <el-form @submit.prevent="submit">
        <el-form-item>
          <el-input ref="inputRef" v-model="token" type="password" size="large" placeholder="管理 Token（ADMIN_TOKEN）"
            :show-password="passwordVisible" autocomplete="current-password" clearable
            @keydown.enter.prevent="submit" />
        </el-form-item>

        <el-alert v-if="errorText" :title="errorText" type="error" :closable="false" show-icon class="login-error" />

        <el-button type="primary" size="large" class="login-submit" :loading="loading" native-type="submit">
          登录
        </el-button>
      </el-form>

      <p class="login-tip muted">
        Token 只用于换取会话 cookie，不会保存在浏览器中；会话有效期 12 小时。
      </p>
    </div>
  </div>
</template>

<style scoped>
.login-page {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 100%;
  background: radial-gradient(circle at 20% 20%, #2b3448 0%, #1f2430 55%, #171b24 100%);
}

.login-card {
  width: 380px;
  padding: 30px 32px 22px;
  background: #fff;
  border-radius: 10px;
  box-shadow: 0 12px 40px rgb(0 0 0 / 35%);
}

.login-card__head {
  margin-bottom: 22px;
}

.login-card__head h1 {
  margin: 0 0 6px;
  font-size: 20px;
  font-weight: 600;
  color: #303133;
}

.login-card__head p {
  margin: 0;
  font-size: 13px;
}

.login-error {
  margin-bottom: 14px;
}

.login-submit {
  width: 100%;
}

.login-tip {
  margin: 18px 0 0;
  font-size: 12px;
  line-height: 1.6;
}
</style>
