import { Minus, Plus } from 'lucide-react'

export function Stepper({ value, min = 1, max, onChange, label = '数量', disabled }: { value: number; min?: number; max: number; onChange: (value: number) => void; label?: string; disabled?: boolean }) {
  return (
    <div className="vc-stepper" role="group" aria-label={label}>
      <button type="button" aria-label="减少" disabled={disabled || value <= min} onClick={() => onChange(value - 1)}>
        <Minus aria-hidden />
      </button>
      <output aria-live="polite">{value}</output>
      <button type="button" aria-label="增加" disabled={disabled || value >= max} onClick={() => onChange(value + 1)}>
        <Plus aria-hidden />
      </button>
    </div>
  )
}
