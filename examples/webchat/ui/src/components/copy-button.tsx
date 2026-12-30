import * as React from "react"
import { CheckIcon, CopyIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"

export function CopyButton({ text }: { text: string }) {
  const [state, setState] = React.useState<"idle" | "copied" | "failed">("idle")
  React.useEffect(() => {
    if (state === "idle") return
    const timer = setTimeout(() => setState("idle"), 1500)
    return () => clearTimeout(timer)
  }, [state])
  const label = { idle: "Copy", copied: "Copied", failed: "Couldn't copy" }[state]
  return (
    <Tooltip>
      <TooltipTrigger
        closeOnClick={false}
        aria-label={label}
        render={<Button variant="ghost" size="icon-sm" />}
        onClick={() => {
          navigator.clipboard.writeText(text).then(
            () => setState("copied"),
            () => setState("failed")
          )
        }}
      >
        {state === "copied" ? <CheckIcon className="text-primary" /> : <CopyIcon />}
      </TooltipTrigger>
      <TooltipContent side="bottom">{label}</TooltipContent>
    </Tooltip>
  )
}
