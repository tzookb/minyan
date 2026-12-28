// The HTTP API of the Go server (server.go). Message and Part mirror agent.Message and its
// content parts; only the fields the page uses are listed.

export type Part = {
  type: string // text, reasoning, tool-call, ...
  text?: string
  toolCallId?: string
  toolName?: string
  toolInput?: Record<string, unknown>
}

export type Message = {
  role: "user" | "assistant" | "toolResult" | "custom"
  content?: Part[]
  stopReason?: string
  errorMessage?: string
  toolCallId?: string
  isError?: boolean
  customType?: string
  data?: unknown
}

export type Model = { id: string; name: string }
export type ChatRow = { id: string; title: string; updated: number }
export type Chat = { id: string; model: string; running: boolean; messages: Message[] }

export type Update =
  | { type: "text" | "thinking" | "error"; text: string }
  | { type: "message"; message: Message }
  | { type: "done" }

async function request(method: string, path: string, body?: unknown) {
  const response = await fetch("/api" + path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  }).catch(() => {
    throw new Error("Can't reach the server. Check that webchat is still running.")
  })
  if (!response.ok) {
    throw new Error((await response.text()).trim() || `The server answered ${response.status}.`)
  }
  return response
}

const json = async <T>(method: string, path: string, body?: unknown) =>
  (await (await request(method, path, body)).json()) as T

const chatPath = (id: string) => `/chats/${encodeURIComponent(id)}`

export const api = {
  models: () => json<Model[]>("GET", "/models"),
  chats: () => json<ChatRow[]>("GET", "/chats"),
  create: (model: string) => json<Chat>("POST", "/chats", { model }),
  get: (id: string) => json<Chat>("GET", chatPath(id)),
  setModel: (id: string, model: string) => json<Chat>("PUT", chatPath(id) + "/model", { model }),
  stop: (id: string) => request("POST", chatPath(id) + "/stop"),

  // send resolves once the server has accepted the message. The result reads the reply: it calls
  // onUpdate for every server-sent event and resolves when the stream ends.
  async send(id: string, text: string) {
    const response = await request("POST", chatPath(id) + "/messages", { text })
    return async (onUpdate: (u: Update) => void) => {
      const reader = response.body!.pipeThrough(new TextDecoderStream()).getReader()
      let buffer = ""
      for (;;) {
        const { value, done } = await reader.read()
        if (done) return
        buffer += value
        for (let end; (end = buffer.indexOf("\n\n")) >= 0; buffer = buffer.slice(end + 2)) {
          onUpdate(JSON.parse(buffer.slice("data: ".length, end)) as Update)
        }
      }
    }
  },
}
