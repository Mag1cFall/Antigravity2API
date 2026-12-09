import { useSyncExternalStore } from 'react'

// settingsDirty 记录设置页当前是否存在未保存修改，供顶栏退出登录等跨组件操作拦截确认
let settingsDirty = false
let discardHandler: (() => void) | undefined
const listeners = new Set<() => void>()

// setSettingsDirty 更新设置页的未保存状态与放弃修改回调
export function setSettingsDirty(dirty: boolean, onDiscard?: () => void) {
  discardHandler = dirty ? onDiscard : undefined
  if (settingsDirty === dirty) return
  settingsDirty = dirty
  for (const listener of listeners) listener()
}

// discardSettings 放弃设置页当前的未保存修改
export function discardSettings() {
  discardHandler?.()
  setSettingsDirty(false)
}

// useSettingsDirty 订阅设置页是否存在未保存修改
export function useSettingsDirty() {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
    () => settingsDirty,
  )
}
