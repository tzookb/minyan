import { ChevronRightIcon } from "lucide-react"

import { Markdown } from "@/components/markdown"
import { MinyanMark } from "@/components/minyan-mark"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { Marker, MarkerContent, MarkerIcon } from "@/components/ui/marker"

export function CompactionMarker({ running, summary }: { running: boolean; summary?: string }) {
  if (running) {
    return (
      <Marker variant="separator" role="status">
        <MinyanMark working className="size-4" />
        <MarkerContent className="shimmer motion-reduce:shimmer-none">Summarizing earlier messages</MarkerContent>
      </Marker>
    )
  }
  return (
    <Collapsible>
      <Marker variant="separator">
        <CollapsibleTrigger className="group/summary flex cursor-pointer items-center gap-1 rounded-md px-1 outline-none hover:text-foreground focus-visible:ring-3 focus-visible:ring-ring/50">
          Earlier messages summarized
          <MarkerIcon className="transition-transform group-aria-expanded/summary:rotate-90">
            <ChevronRightIcon />
          </MarkerIcon>
        </CollapsibleTrigger>
      </Marker>
      <CollapsibleContent className="h-(--collapsible-panel-height) overflow-hidden transition-[height] duration-200 data-ending-style:h-0 data-starting-style:h-0">
        <div className="mt-3 rounded-xl bg-muted px-4 py-3 text-sm">
          <p className="mb-3 text-muted-foreground">
            The model now reads this summary instead of the messages before it. Your messages are all still here.
          </p>
          <Markdown streaming={false}>{summary ?? ""}</Markdown>
        </div>
      </CollapsibleContent>
    </Collapsible>
  )
}
