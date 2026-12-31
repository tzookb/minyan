// The JSON of main.go and data.go.

export type Session = { id: string; type: string; name: string; suggestions: string[] }

export type Step = { id: string; tool: string; label?: string; status: "running" | "done" | "error" }
export type Item = { kind: "user" | "text" | "error"; text: string } | ({ kind: "step" } & Step)

export type Field = { name: string; label: string; kind: "text" | "status" | "date" | "number" | "money" }
export type Value = string | number
export type Row = { id: string } & Record<string, Value>
export type Records = { fields: Field[]; rows: Row[] }

// The program is OpenUI Lang, as the model wrote it. A draft has no version.
export type View = { id: string; title: string; program: string; version: number }

// What the server sends while the model works. Each event has one of these keys.
export type Events = { text: string; step: Step; draft: View; views: View[]; changed: true; error: string; done: true }

async function get<T>(path: string): Promise<T> {
  const res = await fetch(path)
  if (!res.ok) throw new Error(await res.text())
  return res.json()
}

export const api = {
  sessions: () => get<Session[]>("/api/sessions"),
  session: (id: string) => get<{ chat: Item[]; views: View[] }>(`/api/sessions/${id}`),
  closeView: (id: string, view: string) =>
    fetch(`/api/sessions/${id}/views/${encodeURIComponent(view)}`, { method: "DELETE" }),

  async records(id: string, query: Record<string, unknown>): Promise<Records> {
    const res = await fetch(`/api/sessions/${id}/records`, { method: "POST", body: JSON.stringify(query) })
    if (!res.ok) throw new Error(await res.text())
    return res.json()
  },

  check: (id: string, version: number, problems: string[]) =>
    fetch(`/api/sessions/${id}/check`, { method: "POST", body: JSON.stringify({ version, problems }) }),

  async *prompt(id: string, text: string, signal: AbortSignal): AsyncGenerator<Partial<Events>> {
    const res = await fetch(`/api/sessions/${id}/prompt`, { method: "POST", body: JSON.stringify({ text }), signal })
    if (!res.ok || !res.body) throw new Error(await res.text())
    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
    let rest = ""
    for (;;) {
      const { value, done } = await reader.read()
      if (done) return
      const events = (rest + value).split("\n\n")
      rest = events.pop()!
      for (const e of events) yield JSON.parse(e.slice("data: ".length))
    }
  },
}
