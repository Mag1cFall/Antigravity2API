// shellKey 是会话存储中记录宿主的键，刷新页面后仍保持桌面模式
const shellKey = 'antigravity2api.shell'

// readShell 读取 ?shell= 参数并在会话内记住
function readShell(): string | null {
  const shell = new URLSearchParams(window.location.search).get('shell')
  try {
    if (shell) sessionStorage.setItem(shellKey, shell)
    return shell ?? sessionStorage.getItem(shellKey)
  } catch {
    return shell
  }
}

// isDesktop 表示页面运行在桌面壳的无边框窗口中
export const isDesktop = readShell() === 'desktop'

// WindowAction 是顶栏窗口按钮发给桌面壳的动作
type WindowAction = 'minimise' | 'toggle-maximise' | 'close'

declare global {
  interface Window {
    _wails?: { invoke: (message: string) => void }
  }
}

// windowControl 把窗口按钮动作转交桌面壳
export function windowControl(action: WindowAction) {
  window._wails?.invoke('desktop:window:' + action)
}

// maximisedEvent 是桌面壳通知窗口最大化状态变化的页面事件
export const maximisedEvent = 'desktop:maximised'

// showDockIcon 让 macOS 桌面版立即显示或隐藏 Dock 图标
export function showDockIcon(visible: boolean) {
  window._wails?.invoke('desktop:dock:' + (visible ? 'show' : 'hide'))
}

// pickFolder 经桌面壳打开系统选择文件夹对话框，从 start 开始，返回所选路径，取消时为空串
export function pickFolder(title: string, start: string): Promise<string> {
  return new Promise((resolve) => {
    window.addEventListener(
      'desktop:picked',
      (event) => {
        resolve((event as CustomEvent<string>).detail)
      },
      { once: true },
    )
    window._wails?.invoke('desktop:pick:' + JSON.stringify({ title, start }))
  })
}
