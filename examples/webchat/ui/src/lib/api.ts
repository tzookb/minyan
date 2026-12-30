// The HTTP API of the Go server (server.go). Message and Part mirror minyan.Message and its
// content parts; only the fields the page uses are listed.

export type Part = {
  type: string // text, reasoning, tool-call, ...
  text?: string
  url?: string // attached image: where to load it from
  filename?: string // set on a part that names an attached file: its name on the server
  toolCallId?: string
  toolName?: string
  toolInput?: Record<string, unknown>
}

export type Message = {
  id?: string
  role: "user" | "assistant" | "toolResult" | "custom"
  content?: Part[]
  stopReason?: string
  errorMessage?: string
  toolCallId?: string
  isError?: boolean
  customType?: string
  data?: unknown
  timestamp?: number
  model?: string // the model that wrote it
  usage?: Partial<Record<"InputTokens" | "OutputTokens" | "CacheReadTokens" | "CacheWriteTokens", number>>
}

export type Model = { id: string; name: string }
export type ChatRow = { id: string; title: string; updated: number }
export type Chat = {
  id: string
  model: string
  running: boolean
  messages: Message[]
  live: Part[] // what has arrived of the message being written
  queued: Message[] // sent during the reply, not seen by the model yet
  compacting: boolean
  window: number // the context window in tokens
}

export type Update =
  | { type: "text" | "thinking" | "error"; text: string }
  | { type: "message" | "queued"; message: Message }
  | { type: "compacting" }
  | { type: "snapshot"; chat: Chat }
  | { type: "done" }

async function request(method: string, path: string, body?: unknown, signal?: AbortSignal) {
  const response = await fetch("/api" + path, {
    method,
    signal,
    headers: body && !(body instanceof Blob) ? { "Content-Type": "application/json" } : undefined,
    body: body instanceof Blob ? body : body ? JSON.stringify(body) : undefined,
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

  // upload returns the file's name on the server, to send with a message.
  upload: async (id: string, name: string, file: Blob) => {
    const path = `${chatPath(id)}/files?name=${encodeURIComponent(name)}`
    return ((await (await request("POST", path, file)).json()) as { name: string }).name
  },

  // send and watch resolve once the server has accepted the request. The result reads the stream:
  // it calls onUpdate for every server-sent event and resolves when the stream ends. send gives null
  // when a reply was in progress: the message is queued, and the stream of that reply goes on to it.
  send: async (id: string, text: string, files: string[]) => {
    const response = await request("POST", chatPath(id) + "/messages", { text, files })
    return response.status === 202 ? null : reader(response)
  },
  // watch starts with a snapshot of the conversation, then follows the reply in progress, if any.
  watch: async (id: string, signal: AbortSignal) =>
    reader(await request("GET", chatPath(id) + "/stream", undefined, signal)),
}

function reader(response: Response) {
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
}
