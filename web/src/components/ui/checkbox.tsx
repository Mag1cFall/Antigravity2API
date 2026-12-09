import { Check, Minus } from 'lucide-react'
import type { ComponentProps } from 'react'
import { twMerge } from 'tailwind-merge'

// CheckedState 表示复选框的三种勾选状态
type CheckedState = boolean | 'indeterminate'

// CheckboxProps 是复选框的属性，与原 Radix Checkbox 受控接口一致
interface CheckboxProps extends Omit<ComponentProps<'button'>, 'checked' | 'onChange'> {
  checked?: CheckedState
  onCheckedChange?: (checked: CheckedState) => void
}

const checkboxClass =
  'relative inline-flex size-4 shrink-0 items-center justify-center rounded-sm border border-border-strong bg-surface text-primary-foreground transition-colors before:absolute before:-inset-2 enabled:hover:border-primary disabled:cursor-not-allowed disabled:opacity-40 data-[state=checked]:border-primary data-[state=checked]:bg-primary data-[state=indeterminate]:border-primary data-[state=indeterminate]:bg-primary'

// Checkbox 是 16×16 的复选框，checked 为 indeterminate 时显示横线
export function Checkbox({
  className,
  checked = false,
  disabled,
  onCheckedChange,
  onClick,
  onKeyDown,
  ...props
}: CheckboxProps) {
  const state = checked === 'indeterminate' ? 'indeterminate' : checked ? 'checked' : 'unchecked'
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={checked === 'indeterminate' ? 'mixed' : checked}
      data-state={state}
      data-disabled={disabled ? '' : undefined}
      disabled={disabled}
      className={className ? twMerge(checkboxClass, className) : checkboxClass}
      onKeyDown={(event) => {
        onKeyDown?.(event)
        // 按 WAI-ARIA 习惯在表单内按回车不切换复选框
        if (event.key === 'Enter') event.preventDefault()
      }}
      onClick={(event) => {
        onClick?.(event)
        if (!event.defaultPrevented && !disabled) {
          onCheckedChange?.(checked === 'indeterminate' ? true : !checked)
        }
      }}
      {...props}
    >
      {checked !== false && (
        <span>
          {checked === 'indeterminate' ? (
            <Minus size={12} strokeWidth={3} aria-hidden />
          ) : (
            <Check size={12} strokeWidth={3} aria-hidden />
          )}
        </span>
      )}
    </button>
  )
}

// SelectAllCheckbox 是带半选态的全选复选框：selected 为已选数，total 为总数，onCheckedChange 传入勾选或取消勾选的布尔值
export function SelectAllCheckbox({
  selected,
  total,
  onCheckedChange,
  ...props
}: Omit<ComponentProps<typeof Checkbox>, 'checked' | 'onCheckedChange'> & {
  selected: number
  total: number
  onCheckedChange: (checked: boolean) => void
}) {
  return (
    <Checkbox
      checked={selected === 0 ? false : selected === total ? true : 'indeterminate'}
      onCheckedChange={(checked) => {
        onCheckedChange(checked === true)
      }}
      {...props}
    />
  )
}
