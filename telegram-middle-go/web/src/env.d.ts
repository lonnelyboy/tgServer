/// <reference types="vite/client" />

export {}

declare module 'vue-router' {
  interface RouteMeta {
    /** 无需登录即可访问（仅 /login） */
    public?: boolean
    /** 页面标题（document.title / 顶栏） */
    title?: string
  }
}
