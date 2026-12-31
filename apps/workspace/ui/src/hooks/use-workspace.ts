import * as React from "react"

import { api, type Events, type Item, type Session, type View } from "@/lib/api"

type State = {
  chat: Item[]
  views: View[]
  draft: View | null // the view the model is writing
  running: boolean
  changes: number // goes up when records change, for the views to load them again
}

type Change =
  | { type: "opened"; chat: Item[]; views: View[] }
  | { type: "asked"; text: string }
  | { type: "event"; event: Partial<Events> }
  | { type: "closed"; view: string }
  | { type: "failed"; text: string }
  | { type: "finished" }

const nothing: State = { chat: [], views: [], draft: null, running: false, changes: 0 }

function reduce(state: State, change: Change): State {
  switch (change.type) {
    case "opened":
      return { ...state, chat: change.chat, views: change.views, draft: null }
    case "asked":
      return { ...state, running: true, chat: [...state.chat, { kind: "user", text: change.text }] }
    case "closed":
      return { ...state, views: state.views.filter((v) => v.id !== change.view) }
    case "failed":
      return { ...state, chat: [...state.chat, { kind: "error", text: change.text }] }
    case "finished":
      return { ...state, running: false, draft: null }
    case "event":
      return receive(state, change.event)
  }
}

function receive(state: State, { text, step, draft, views, changed, error }: Partial<Events>): State {
  if (text !== undefined) {
    const last = state.chat.at(-1)
    return last?.kind === "text"
      ? { ...state, chat: [...state.chat.slice(0, -1), { kind: "text", text: last.text + text }] }
      : { ...state, chat: [...state.chat, { kind: "text", text }] }
  }
  if (step) {
    const known = state.chat.some((i) => i.kind === "step" && i.id === step.id)
    const chat: Item[] = known
      ? state.chat.map((i) => (i.kind === "step" && i.id === step.id ? { ...i, ...step } : i))
      : [...state.chat, { kind: "step", ...step }]
    // An empty draft holds the place until the first line is there.
    const starts = !known && step.tool === "show_view"
    return { ...state, chat, draft: starts ? { id: "", title: "", program: "", version: 0 } : state.draft }
  }
  if (draft) return { ...state, draft }
  if (views) return { ...state, views, draft: null }
  if (changed) return { ...state, changes: state.changes + 1 }
  if (error) return { ...state, chat: [...state.chat, { kind: "error", text: error }] }
  return state
}

export function useWorkspace() {
  const [sessions, setSessions] = React.useState<Session[]>([])
  const [id, setID] = React.useState("")
  const [state, change] = React.useReducer(reduce, nothing)
  const run = React.useRef<AbortController>(null)

  const open = React.useCallback(async (session: string) => {
    try {
      const saved = await api.session(session)
      setID(session)
      change({ type: "opened", ...saved })
    } catch (e) {
      change({ type: "failed", text: `Could not open this session: ${message(e)}` })
    }
  }, [])

  React.useEffect(() => {
    api.sessions().then(
      (all) => {
        setSessions(all)
        void open(all[0].id)
      },
      (e) => change({ type: "failed", text: `Could not reach the server: ${message(e)}` })
    )
  }, [open])

  async function ask(text: string) {
    if (run.current || !id) return
    const abort = (run.current = new AbortController())
    change({ type: "asked", text })
    try {
      for await (const event of api.prompt(id, text, abort.signal)) change({ type: "event", event })
    } catch (e) {
      // After a stop, the server knows what was kept.
      if (abort.signal.aborted) await open(id)
      else change({ type: "failed", text: `That didn't work: ${message(e)}` })
    }
    run.current = null
    change({ type: "finished" })
  }

  return {
    ...state,
    sessions,
    session: sessions.find((s) => s.id === id),
    open,
    ask,
    stop: () => run.current?.abort(),
    closeView(view: string) {
      change({ type: "closed", view })
      void api.closeView(id, view)
    },
  }
}

export type Workspace = ReturnType<typeof useWorkspace>

const message = (e: unknown) => (e instanceof Error ? e.message : String(e))
