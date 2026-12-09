import { useEffect, useState } from 'react'

// useNow 返回按 interval 毫秒刷新的当前时间，enabled 为假时不启动定时器
export function useNow(interval: number, enabled = true) {
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    if (!enabled) return
    const timer = setInterval(() => {
      setNow(new Date())
    }, interval)
    return () => {
      clearInterval(timer)
    }
  }, [interval, enabled])
  return now
}
