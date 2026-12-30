// The HTTP API of package chat (../../../server.go). Message and Part mirror minyan.Message and its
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

export type Model = { id: string; name: string; group?: string }
// What the app around the chat brings (Page in chat.go).
export type Page = { title: string; text: string; suggestions?: string[]; settings?: boolean; native?: boolean }
// A tool call that waits for the user's yes.
export type Ask = { id: string; tool: string; args: Record<string, unknown> }
export type ChatRow = { id: string; title: string; updated: number }
export type Chat = {
  id: string
  model: string
  running: boolean
  messages: Message[]
  live: Part[] // what has arrived of the message being written
  queued: Message[] // sent during the reply, not seen by the model yet
  asking: Ask[]
  compacting: boolean
  window: number // the context window in tokens
}

export type Update =
  | { type: "text" | "thinking" | "error"; text: string }
  | { type: "message" | "queued"; message: Message }
  | { type: "ask" | "answered"; ask: Ask }
  | { type: "compacting" }
  | { type: "snapshot"; chat: Chat }
  | { type: "done" }

export async function request(method: string, path: string, body?: unknown, signal?: AbortSignal) {
  const response = await fetch("/api" + path, {
    method,
    signal,
    headers: body && !(body instanceof Blob) ? { "Content-Type": "application/json" } : undefined,
    body: body instanceof Blob ? body : body ? JSON.stringify(body) : undefined,
  }).catch(() => {
    throw new Error("Can't reach the server. Check that the app is still running.")
  })
  if (!response.ok) {
    throw new Error((await response.text()).trim() || `The server answered ${response.status}.`)
  }
  return response
}

export const json = async <T>(method: string, path: string, body?: unknown) =>
  (await (await request(method, path, body)).json()) as T

const chatPath = (id: string) => `/chats/${encodeURIComponent(id)}`

let native = false

export const api = {
  page: async () => {
    const page = await json<Page>("GET", "/page")
    native = !!page.native
    return page
  },
  models: () => json<Model[]>("GET", "/models"),
  chats: () => json<ChatRow[]>("GET", "/chats"),
  create: (model: string) => json<Chat>("POST", "/chats", { model }),
  get: (id: string) => json<Chat>("GET", chatPath(id)),
  setModel: (id: string, model: string) => json<Chat>("PUT", chatPath(id) + "/model", { model }),
  remove: (id: string) => request("DELETE", chatPath(id)),
  answer: (id: string, ask: string, allow: boolean, always = false) =>
    request("POST", `${chatPath(id)}/approvals/${ask}`, { allow, always }),
  openLink: (url: string) => request("POST", "/open", { url }),
  stop: (id: string) => request("POST", chatPath(id) + "/stop"),

  // upload returns the file's name on the server, to send with a message.
  upload: async (id: string, name: string, file: Blob) => {
    const path = `${chatPath(id)}/files?name=${encodeURIComponent(name)}`
    return ((await (await request("POST", path, file)).json()) as { name: string }).name
  },

  // send and watch resolve once the server has accepted the request. The result reads the stream:
  // it calls onUpdate for every server-sent event and resolves when the stream ends. send gives null
  // when there is no stream: a reply was in progress, which goes on to the message, or this is the
  // desktop app. watch has the updates then.
  send: async (id: string, text: string, files: string[]) => {
    const response = await request("POST", chatPath(id) + "/messages" + (native ? "?wait=no" : ""), { text, files })
    return response.status === 202 ? null : reader(response)
  },
  // watch starts with a snapshot of the conversation, then follows the reply in progress, if any.
  watch: async (id: string, signal: AbortSignal) =>
    native ? watchNative(id, signal) : reader(await request("GET", chatPath(id) + "/stream", undefined, signal)),
}

// watchNative gets the updates from Go inside the desktop app. Its webview on Windows would hold an HTTP
// response back until it is complete.
async function watchNative(id: string, signal: AbortSignal) {
  const { Stream } = await import("@wailsio/runtime")
  return (onUpdate: (u: Update) => void) =>
    new Promise<void>((resolve) => {
      const stream = Stream("watch")
      const text = new TextDecoder()
      signal.addEventListener("abort", () => stream.close())
      stream.onopen = () => stream.send(id)
      stream.onmessage = ({ data }: MessageEvent) =>
        onUpdate(JSON.parse(typeof data === "string" ? data : text.decode(data)) as Update)
      stream.onclose = () => resolve()
      if (signal.aborted) stream.close()
    })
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
