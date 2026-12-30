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

export type Item =
  | { kind: "user"; id: string; text: string; time?: number }
  | { kind: "model"; id: string; model: string; first: boolean }
  | { kind: "compaction"; id: string; running: boolean; summary?: string }
  | { kind: "agent"; id: string; blocks: Block[]; time?: number }

const textOf = (m: Message) =>
  (m.content ?? []).map((p) => (p.type === "text" ? (p.text ?? "") : "")).join("")

// toolCall names the tool that ran: pi-go runs deferred tools through call_tool.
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
      items.push({ kind: "user", id, text: textOf(m), time: m.timestamp })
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

// contextUsed is how many tokens the conversation took at the last reply, or null when that is not
// known: before the first reply, and between a compaction and the reply after it.
export function contextUsed(messages: Message[]) {
  for (const m of messages.toReversed()) {
    if (m.customType === "compaction") return null
    if (m.role !== "assistant") continue
    const u = m.usage ?? {}
    const input = (u.InputTokens ?? 0) + (u.CacheReadTokens ?? 0) + (u.CacheWriteTokens ?? 0)
    if (input > 0) return input + (u.OutputTokens ?? 0)
  }
  return null
}
