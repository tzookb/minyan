// The settings API of the desktop app (../../../../desktop/app/routes.go). Every change answers with the
// new settings.
import { json } from "@/lib/api"

export type Field = { id: string; label: string; hint?: string; secret?: boolean; optional?: boolean }
export type Vendor = { id: string; name: string; fields: Field[]; lists: boolean }
export type Choice = { id: string; name: string; window?: number; noTools?: boolean }
export type Connection = {
  id: string
  vendor: string
  name: string
  values: Record<string, string>
  saved: Record<string, boolean> // secret fields that have a value
  models: Choice[]
}
export type Server = {
  id: string
  name: string
  command?: string
  url?: string
  off?: boolean
  state: "off" | "connecting" | "ready" | "failed"
  error?: string
  tools: string[]
  secret: boolean // environment variables or headers are saved
}
export type Settings = {
  instructions: string
  reasoning: string
  shell: boolean
  default: string
  allowed: string[]
  vendors: Vendor[]
  connections: Connection[]
  servers: Server[]
  keys: "keychain" | "file"
}

const path = (kind: string, id: string) => `/${kind}/${encodeURIComponent(id)}`

export const settings = {
  get: () => json<Settings>("GET", "/settings"),
  change: (change: Partial<Pick<Settings, "instructions" | "reasoning" | "shell" | "default">>) =>
    json<Settings>("PUT", "/settings", change),
  addConnection: (vendor: string) => json<Settings>("POST", "/connections", { vendor }),
  changeConnection: (id: string, change: { name?: string; values?: Record<string, string>; models?: Choice[] }) =>
    json<Settings>("PUT", path("connections", id), change),
  removeConnection: (id: string) => json<Settings>("DELETE", path("connections", id)),
  offered: (id: string) => json<Choice[]>("GET", path("connections", id) + "/models"),
  addServer: (server: { name: string; command?: string; url?: string; secret?: string }) =>
    json<Settings>("POST", "/servers", server),
  changeServer: (id: string, change: { off?: boolean; command?: string; url?: string; secret?: string }) =>
    json<Settings>("PUT", path("servers", id), change),
  removeServer: (id: string) => json<Settings>("DELETE", path("servers", id)),
  askAgain: (tool: string) => json<Settings>("DELETE", path("allowed", tool)),
}
