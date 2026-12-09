import { type RefObject, useEffect } from 'react'

import { topModalElement } from '@/components/ui/dialog'

// isTyping 判断焦点是否在可输入的元素上
function isTyping(target: EventTarget | null) {
  return (
    target instanceof HTMLElement &&
    (target.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(target.tagName))
  )
}

// useFocusShortcut 在未输入且没有前景弹窗遮挡时按 / 聚焦指定输入框；有叠放弹层时只在最顶层弹层内生效
export function useFocusShortcut(ref: RefObject<HTMLInputElement | null>) {
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (
        event.key !== '/' ||
        event.ctrlKey ||
        event.metaKey ||
        event.altKey ||
        isTyping(event.target)
      )
        return
      const input = ref.current
      if (!input) return
      const dialogs = document.querySelectorAll('[role="dialog"][data-state="open"]')
      const topDialog = topModalElement() ?? dialogs[dialogs.length - 1]
      if (topDialog && !topDialog.contains(input)) return
      event.preventDefault()
      input.focus()
    }
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('keydown', onKey)
    }
  }, [ref])
}
