import * as React from "react"
import { XIcon } from "lucide-react"

import { LiveView } from "@/components/live-view"
import { MinyanMark } from "@/components/minyan-mark"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import type { Workspace } from "@/hooks/use-workspace"
import type { View } from "@/lib/api"

// Canvas shows the views of a session. The one being written takes the place of the one it replaces,
// or comes last.
export function Canvas({ workspace }: { workspace: Workspace }) {
  const { views, draft, closeView } = workspace
  const all = views.map((v) => (v.id === draft?.id ? draft : v))
  if (draft && !all.includes(draft)) all.push(draft)

  if (all.length === 0) {
    return (
      <Empty className="h-full">
        <EmptyHeader>
          <EmptyMedia>
            <MinyanMark className="size-12" />
          </EmptyMedia>
          <EmptyTitle className="text-2xl font-semibold">What do you want to see?</EmptyTitle>
          <EmptyDescription className="text-base">Ask for it in the chat. The view is built here, and follows your records from then on.</EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }
  return (
    <div className="mx-auto grid max-w-4xl gap-12 px-4 pt-2 pb-16 md:px-8">
      {all.map((v) => (
        <Article key={v.id || "new"} view={v} building={v === draft}>
          <LiveView view={v} writing={v === draft} workspace={workspace} />
          {v === draft ? <Skeleton className="h-24 rounded-xl" /> : null}
          {v !== draft && (
            <Button
              variant="ghost"
              size="icon-lg"
              className="absolute -top-1 right-0 text-muted-foreground"
              aria-label={`Close ${v.title}`}
              onClick={() => closeView(v.id)}
            >
              <XIcon />
            </Button>
          )}
        </Article>
      ))}
    </div>
  )
}

function Article({ view, building, children }: { view: View; building: boolean; children: React.ReactNode }) {
  const ref = React.useRef<HTMLElement>(null)
  React.useEffect(() => {
    if (building) ref.current?.scrollIntoView({ block: "start", behavior: "smooth" })
  }, [building])
  return (
    <article ref={ref} className="relative grid scroll-mt-4 gap-4" aria-busy={building}>
      <header className="flex min-h-8 items-center justify-between gap-3 pr-10">
        {view.title ? (
          <h2 className="text-2xl font-semibold tracking-tight">{view.title}</h2>
        ) : (
          <Skeleton className="h-7 w-48" />
        )}
        {building && (
          <Badge variant="secondary" className="-mr-10 h-7 gap-1.5 px-3">
            <MinyanMark working className="size-3.5" />
            Building
          </Badge>
        )}
      </header>
      {children}
    </article>
  )
}
