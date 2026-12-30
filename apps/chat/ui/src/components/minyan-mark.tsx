import { cn } from "cn"

// Ten dots, one for each person in a minyan, in rows of one to four.
const dots = [1, 2, 3, 4].flatMap((n, row) =>
  Array.from({ length: n }, (_, i) => ({ x: 12 + (i - (n - 1) / 2) * 5.6, y: 4.6 + row * 4.9, row })),
)

// MinyanMark is the logo. A wave runs through the dots while the agent works.
export function MinyanMark({ working = false, className }: { working?: boolean; className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="currentColor"
      aria-hidden="true"
      className={cn("size-5 shrink-0 text-primary", working && "minyan-working", className)}
    >
      {dots.map(({ x, y, row }) => (
        <circle key={`${x},${y}`} cx={x} cy={y} r="2.1" style={{ animationDelay: `${row * 130}ms` }} />
      ))}
    </svg>
  )
}
