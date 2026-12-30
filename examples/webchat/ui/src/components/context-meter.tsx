import { cn } from "cn"

import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"

const count = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 })

// ContextMeter shows how much of the model's context window the conversation takes. When it is
// nearly full, minyan summarizes the older messages.
export function ContextMeter({ used, size }: { used: number; size: number }) {
  const share = Math.min(used / size, 1)
  const label = `${count.format(used)} of ${count.format(size)} tokens used`
  return (
    <Tooltip>
      <TooltipTrigger
        type="button"
        aria-label={label}
        className="flex size-8 cursor-default items-center justify-center rounded-lg outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
      >
        <svg viewBox="0 0 20 20" className="size-4.5 -rotate-90" fill="none" strokeWidth="2.5" aria-hidden="true">
          <circle cx="10" cy="10" r="8" className="stroke-border" />
          <circle
            cx="10"
            cy="10"
            r="8"
            pathLength="100"
            strokeLinecap="round"
            // Never less than a dot, so that an almost empty window still reads as a meter.
            strokeDasharray={`${Math.max(share * 100, 1)} 100`}
            className={cn("transition-[stroke-dasharray] duration-500", share > 0.8 ? "stroke-destructive" : "stroke-primary")}
          />
        </svg>
      </TooltipTrigger>
      <TooltipContent className="flex-col items-start gap-0.5">
        <span className="font-medium">{label}</span>
        <span className="opacity-80">Older messages are summarized before it runs out.</span>
      </TooltipContent>
    </Tooltip>
  )
}
