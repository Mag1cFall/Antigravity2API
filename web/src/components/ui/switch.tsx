import type { ComponentProps } from 'react'

// SwitchProps 是开关的属性，与原 Radix Switch 受控接口一致
interface SwitchProps extends Omit<ComponentProps<'button'>, 'checked' | 'onChange'> {
  checked?: boolean
  onCheckedChange?: (checked: boolean) => void
}

// Switch 是 40×20 的开关，状态切换只移动圆钮
export function Switch({
  checked = false,
  disabled,
  onCheckedChange,
  onClick,
  ...props
}: SwitchProps) {
  const state = checked ? 'checked' : 'unchecked'
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      data-state={state}
      data-disabled={disabled ? '' : undefined}
      disabled={disabled}
      className="inline-flex h-icon w-control-lg shrink-0 items-center rounded-full border-2 border-transparent bg-switch-off transition-[background-color,opacity] enabled:hover:opacity-80 disabled:cursor-not-allowed disabled:opacity-40 data-[state=checked]:bg-primary data-[state=checked]:enabled:hover:bg-primary-hover data-[state=checked]:enabled:hover:opacity-100"
      onClick={(event) => {
        onClick?.(event)
        if (!event.defaultPrevented && !disabled) {
          onCheckedChange?.(!checked)
        }
      }}
      {...props}
    >
      <span
        data-state={state}
        className="block size-4 rounded-full bg-white transition-transform duration-200 ease-out data-[state=checked]:translate-x-icon"
      />
    </button>
  )
}
