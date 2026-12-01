/** CartPilot 字标：一枚 V 形折线，三端共用。 */
export function Logo({ suffix, size = 20 }: { suffix?: string; size?: number }) {
  return (
    <span className="vc-logo" style={{ fontSize: size * 0.8 }}>
      <svg width={size} height={size} viewBox="0 0 64 64" aria-hidden>
        <rect width="64" height="64" rx="15" fill="currentColor" />
        <path d="M18 20 32 46 46 20" fill="none" stroke="var(--vc-bg)" strokeWidth="6" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
      <span>CartPilot</span>
      {suffix && <span className="vc-logo__suffix">{suffix}</span>}
    </span>
  )
}
