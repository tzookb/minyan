import { cn } from "cn"

// PiMark is the logo. It walks while the agent works.
export function PiMark({ walking = false, className }: { walking?: boolean; className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.6"
      strokeLinecap="round"
      aria-hidden="true"
      className={cn("size-5 shrink-0 text-primary", walking && "pi-walking", className)}
    >
      <path d="M4 7h16" />
      <path className="pi-leg origin-[9px_7px]" d="M9 7v11" />
      <path className="pi-leg origin-[15px_7px]" d="M15 7v11" />
    </svg>
  )
}
