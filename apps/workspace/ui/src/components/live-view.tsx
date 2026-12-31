import * as React from "react"
import { createParser, Renderer, useRendererQuery, type ActionEvent } from "@openuidev/react-lang"

import { buttonVariants } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import type { Workspace } from "@/hooks/use-workspace"
import { api, type View } from "@/lib/api"
import { Page } from "@/lib/page"
import { library } from "@/library"

const parser = createParser(library.toJSONSchema(), library.root)

// LiveView runs the program of a view. OpenUI sends its queries to the server when the view opens, so
// the data is of today however old the program is.
export function LiveView({ view, writing, workspace }: { view: View; writing: boolean; workspace: Workspace }) {
  const { running, changes, session, ask } = workspace
  const id = session?.id ?? ""
  const [problems] = React.useState(() => new Set<string>())
  const page = React.useMemo(() => ({ busy: running, problems }), [running, problems])
  const tools = React.useMemo(() => ({ find_records: (args: Record<string, unknown>) => api.records(id, args) }), [id])
  const act = (e: ActionEvent) => {
    if (e.type === "continue_conversation") void ask(e.humanFriendlyMessage)
  }
  return (
    <Page value={page}>
      <Renderer.Root response={view.program} library={library} isStreaming={writing} toolProvider={tools} onAction={act}>
        <Renderer.Content />
        <Renderer.QueryError>
          <Card>
            <CardContent className="flex flex-wrap items-center justify-between gap-3">
              The records for this view could not be loaded.
              <Renderer.Retry className={buttonVariants({ variant: "outline" })}>Try again</Renderer.Retry>
            </CardContent>
          </Card>
        </Renderer.QueryError>
        <Refresh changes={changes} />
        {!writing && view.version > 0 && <Check session={id} view={view} problems={problems} />}
      </Renderer.Root>
    </Page>
  )
}

// Refresh runs the queries again when records changed, and when the user comes back to the page.
function Refresh({ changes }: { changes: number }) {
  const { refresh, isLoading } = useRendererQuery()
  const latest = React.useRef(refresh)
  React.useEffect(() => void (latest.current = refresh))
  const done = React.useRef(changes)
  React.useEffect(() => {
    if (done.current === changes || isLoading) return
    done.current = changes
    latest.current?.()
  }, [changes, isLoading])
  React.useEffect(() => {
    const back = () => document.visibilityState === "visible" && latest.current?.()
    document.addEventListener("visibilitychange", back)
    return () => document.removeEventListener("visibilitychange", back)
  }, [])
  return null
}

// Check tells the server how a view turned out once its data is there: what the parser, the queries
// and the components have to say about it. The server passes that on to the model.
function Check({ session, view, problems }: { session: string; view: View; problems: Set<string> }) {
  const { isLoading, errors } = useRendererQuery()
  const checked = React.useRef(0)
  React.useEffect(() => {
    if (isLoading || checked.current === view.version) return
    // Queries start, and components report, right after they are drawn.
    const wait = setTimeout(() => {
      checked.current = view.version
      const { meta } = parser.parse(view.program)
      void api.check(session, view.version, [
        ...meta.errors.map((e) => `${e.statementId}: ${e.message}`),
        ...meta.unresolved.map((name) => `${name} is used but never defined`),
        ...errors.map((e) => `${e.statementId ?? "query"}: ${e.message}`),
        ...problems,
      ])
    }, 150)
    return () => clearTimeout(wait)
  }, [session, view, isLoading, errors, problems])
  return null
}
