import type { Message, Part } from "@/lib/api"

export type Step =
  | { kind: "reasoning"; text: string; running: boolean }
  | {
      kind: "tool"
      name: string
      input: Record<string, unknown>
      status: "running" | "done" | "error"
      result?: string
    }

export type Block =
  | { kind: "steps"; steps: Step[] }
  | { kind: "text"; text: string; streaming: boolean }
  | { kind: "problem"; text: string }

export type Attached = { name: string; image?: string } // image: where to load it from

export type Item =
  | { kind: "user"; id: string; text: string; files: Attached[]; time?: number }
  | { kind: "model"; id: string; model: string; first: boolean }
  | { kind: "compaction"; id: string; running: boolean; summary?: string }
  | { kind: "agent"; id: string; blocks: Block[]; time?: number }

const textOf = (m: Message) =>
  (m.content ?? []).map((p) => (p.type === "text" ? (p.text ?? "") : "")).join("")

// A part with a filename names an attached file; the rest of a user message was typed. The server
// puts "3fa9c21b-" before the name the file had.
const filesOf = (m: Message): Attached[] =>
  (m.content ?? []).flatMap((p) => (p.filename ? [{ name: p.filename.slice(9), image: p.url }] : []))
const typedIn = (m: Message) => textOf({ ...m, content: m.content?.filter((p) => !p.filename) })

// toolCall names the tool that ran: minyan runs deferred tools through call_tool.
function toolCall(part: Part) {
  const input = part.toolInput ?? {}
  if (part.toolName !== "call_tool" || typeof input.name !== "string") {
    return { name: part.toolName ?? "", input }
  }
  let args = input.arguments ?? {}
  if (typeof args === "string") {
    try {
      args = JSON.parse(args)
    } catch {
      args = { arguments: args }
    }
  }
  return { name: input.name, input: args as Record<string, unknown> }
}

// toItems turns the flat transcript into what the page draws. Everything the agent does between
// two user messages (several model calls, tools in between) becomes one item.
export function toItems(messages: Message[], live: Part[], running: boolean, compacting: boolean): Item[] {
  const results = new Map(
    messages.filter((m) => m.role === "toolResult").map((m) => [m.toolCallId, m])
  )
  const items: Item[] = []

  const agent = (id: string, time?: number) => {
    const last = items.at(-1)
    if (last?.kind === "agent") return last.blocks
    const blocks: Block[] = []
    items.push({ kind: "agent", id, blocks, time })
    return blocks
  }

  const addParts = (blocks: Block[], parts: Part[], streaming: boolean, tools: boolean) => {
    const step = (s: Step) => {
      const last = blocks.at(-1)
      if (last?.kind === "steps") last.steps.push(s)
      else blocks.push({ kind: "steps", steps: [s] })
    }
    parts.forEach((part, i) => {
      if (part.type === "text" && part.text?.trim()) {
        blocks.push({ kind: "text", text: part.text, streaming })
      } else if (part.type === "reasoning" && part.text?.trim()) {
        step({ kind: "reasoning", text: part.text, running: streaming && i === parts.length - 1 })
      } else if (part.type === "tool-call" && tools) {
        const result = results.get(part.toolCallId)
        step({
          kind: "tool",
          ...toolCall(part),
          status: result ? (result.isError ? "error" : "done") : running ? "running" : "error",
          result: result && textOf(result),
        })
      }
    })
  }

  // A request that was too long is compacted and sent again: its error is not worth showing.
  const retried = (i: number) => {
    const next = messages[i + 1]
    return (
      next?.customType === "compaction" && (next.data as { reason?: string } | undefined)?.reason === "overflow"
    )
  }

  messages.forEach((m, i) => {
    const id = String(i)
    if (m.role === "user") {
      items.push({ kind: "user", id, text: typedIn(m), files: filesOf(m), time: m.timestamp })
    } else if (m.role === "custom" && m.customType === "model_change") {
      // Several changes in a row, with nothing written in between: keep the last.
      if (items.at(-1)?.kind === "model") items.pop()
      items.push({ kind: "model", id, model: String(m.data), first: items.length === 0 })
    } else if (m.role === "custom" && m.customType === "compaction") {
      const { summary } = (m.data ?? {}) as { summary?: string }
      items.push({ kind: "compaction", id, running: false, summary })
    } else if (m.role === "assistant" && !(m.stopReason === "error" && retried(i))) {
      const blocks = agent(id, m.timestamp)
      const failed = m.stopReason === "error" || m.stopReason === "aborted"
      addParts(blocks, m.content ?? [], false, !failed)
      if (m.stopReason === "aborted") {
        blocks.push({ kind: "problem", text: "Stopped before the reply was finished." })
      } else if (m.stopReason === "error") {
        blocks.push({ kind: "problem", text: `The model didn't answer: ${m.errorMessage || "unknown error"}` })
      } else if (m.stopReason === "length") {
        blocks.push({ kind: "problem", text: "The reply hit the length limit." })
      }
    }
  })

  if (running && compacting) {
    items.push({ kind: "compaction", id: String(messages.length), running: true })
  } else if (running) {
    const blocks = agent(String(messages.length))
    addParts(blocks, live, true, true)
    // Nothing visible is happening: the model has not started, or is between two steps.
    const last = blocks.at(-1)
    const busy =
      (last?.kind === "text" && last.streaming) ||
      (last?.kind === "steps" && last.steps.some((s) => (s.kind === "tool" ? s.status === "running" : s.running)))
    if (!busy) {
      const waiting: Step = { kind: "reasoning", text: "", running: true }
      if (last?.kind === "steps") last.steps.push(waiting)
      else blocks.push({ kind: "steps", steps: [waiting] })
    }
  }
  return items
}

export type Tokens = { uncached: number; cacheRead: number; cacheWrite: number; output: number }

// tokensOf splits the usage of one model call. The provider's InputTokens leaves out what was read
// from or written to the cache.
function tokensOf(m: Message): Tokens {
  const u = m.usage ?? {}
  return {
    uncached: u.InputTokens ?? 0,
    cacheRead: u.CacheReadTokens ?? 0,
    cacheWrite: u.CacheWriteTokens ?? 0,
    output: u.OutputTokens ?? 0,
  }
}

const inputOf = (t: Tokens) => t.uncached + t.cacheRead + t.cacheWrite

// tokenUsage is what the last assistant message used and the sum over the conversation, including
// the calls that wrote compaction summaries. It is null until a reply has reported its usage.
export function tokenUsage(messages: Message[]): { last: Tokens; total: Tokens } | null {
  let last: Tokens | null = null
  const total: Tokens = { uncached: 0, cacheRead: 0, cacheWrite: 0, output: 0 }
  for (const m of messages) {
    const t = tokensOf(m)
    total.uncached += t.uncached
    total.cacheRead += t.cacheRead
    total.cacheWrite += t.cacheWrite
    total.output += t.output
    // A failed or stopped reply reports nothing.
    if (m.role === "assistant" && inputOf(t) + t.output > 0) last = t
  }
  return last && { last, total }
}

// contextUsed is how many tokens the conversation took at the last reply, or null when that is not
// known: before the first reply, and between a compaction and the reply after it.
export function contextUsed(messages: Message[]) {
  for (const m of messages.toReversed()) {
    if (m.customType === "compaction") return null
    if (m.role !== "assistant") continue
    const t = tokensOf(m)
    if (inputOf(t) > 0) return inputOf(t) + t.output
  }
  return null
}
