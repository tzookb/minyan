import type { Tokens } from "@/lib/transcript"

const count = new Intl.NumberFormat("en")

// TokenUsage shows what the last model call used, and the whole conversation so far.
export function TokenUsage({ last, total }: { last: Tokens; total: Tokens }) {
  return (
    <div className="flex flex-col gap-1 px-2 pt-2 text-xs text-muted-foreground tabular-nums">
      <Line label="Last message" tokens={last} />
      <Line label="Conversation" tokens={total} />
    </div>
  )
}

function Line({ label, tokens }: { label: string; tokens: Tokens }) {
  const input = tokens.uncached + tokens.cacheRead + tokens.cacheWrite
  const cached = input > 0 ? Math.round((tokens.cacheRead / input) * 100) : 0
  const details = [
    `Input: ${count.format(input)} tokens`,
    `  read from cache: ${count.format(tokens.cacheRead)}`,
    `  written to cache: ${count.format(tokens.cacheWrite)}`,
    `  not cached: ${count.format(tokens.uncached)}`,
    `Output: ${count.format(tokens.output)} tokens`,
  ].join("\n")
  return (
    <p title={details}>
      <span className="font-medium text-foreground">{label}</span> {count.format(input)} in (
      {count.format(tokens.cacheRead)} cached, {cached}%) · {count.format(tokens.cacheWrite)} cache write ·{" "}
      {count.format(tokens.output)} out
    </p>
  )
}
