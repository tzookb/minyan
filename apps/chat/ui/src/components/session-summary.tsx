import * as React from "react"
import { cn } from "cn"

import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { inputOf, totalOf, type Session, type Tokens } from "@/lib/transcript"

const count = new Intl.NumberFormat("en")
const percent = new Intl.NumberFormat("en", { style: "percent", maximumFractionDigits: 0 })
const when = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" })

// The parts of a total, in the order they are drawn.
const parts: { key: keyof Tokens; name: string; color: string }[] = [
  { key: "cacheRead", name: "Input, read from cache", color: "bg-primary/35" },
  { key: "cacheWrite", name: "Input, written to cache", color: "bg-primary/65" },
  { key: "uncached", name: "Input, not cached", color: "bg-primary" },
  { key: "output", name: "Output", color: "bg-foreground" },
]

// SessionSummary is everything the conversation used, from its first message on.
export function SessionSummary(props: {
  open: boolean
  onOpen: (open: boolean) => void
  session: Session
  contextUsed: number | null
  contextWindow: number
}) {
  const { session: s, contextUsed, contextWindow } = props
  const total = totalOf(s.total)
  return (
    <Sheet open={props.open} onOpenChange={props.onOpen}>
      <SheetContent className="gap-0 overflow-y-auto">
        <SheetHeader>
          <SheetTitle>Session summary</SheetTitle>
          <SheetDescription>Every model call since the first message. Updates after each one.</SheetDescription>
        </SheetHeader>
        <div className="flex flex-col gap-6 px-4 pb-6 tabular-nums">
          <section>
            <p className="text-3xl font-semibold tracking-tight">{count.format(total)}</p>
            <p className="text-muted-foreground">total tokens</p>
            {total > 0 && (
              <div className="mt-3 flex h-2 gap-0.5 overflow-hidden rounded-full" aria-hidden="true">
                {parts.map((p) =>
                  s.total[p.key] > 0 ? (
                    <span key={p.key} className={p.color} style={{ flexGrow: s.total[p.key], flexBasis: 2 }} />
                  ) : null
                )}
              </div>
            )}
            <dl className="mt-3 flex flex-col gap-1.5">
              {parts.map((p) => (
                <Line key={p.key} name={p.name} color={p.color} value={count.format(s.total[p.key])} />
              ))}
              {inputOf(s.total) > 0 && (
                <Line name="Share of input from cache" value={percent.format(s.total.cacheRead / inputOf(s.total))} />
              )}
            </dl>
          </section>

          {s.models.length > 0 && (
            <Section title="By model">
              {s.models.map((m) => (
                <Line
                  key={m.model}
                  name={`${m.model || "Unknown model"}, ${plural(m.calls, "call")}`}
                  value={count.format(totalOf(m.tokens))}
                />
              ))}
            </Section>
          )}

          <Section title="Context now">
            <Line
              name="Tokens in the model's context"
              value={contextUsed === null ? "Known after the next reply" : count.format(contextUsed)}
            />
            {contextWindow > 0 && <Line name="Context window" value={count.format(contextWindow)} />}
            {s.last && <Line name="Last model call" value={`${count.format(inputOf(s.last))} in, ${count.format(s.last.output)} out`} />}
          </Section>

          <Section title="Activity">
            <Line name="Your messages" value={count.format(s.questions)} />
            <Line name="Tool calls" value={count.format(s.toolCalls)} />
            <Line
              name="Times summarized"
              value={
                s.compactions.count > 0
                  ? `${count.format(s.compactions.count)} (${count.format(totalOf(s.compactions.tokens))} tokens)`
                  : "0"
              }
            />
            {s.started && <Line name="Started" value={when.format(s.started)} />}
            {s.updated && <Line name="Last message" value={when.format(s.updated)} />}
          </Section>

          <p className="text-xs text-muted-foreground">
            Each call sends the conversation again, so the total grows faster than the context. Stopped and failed
            replies don't report their tokens and are not included.
          </p>
        </div>
      </SheetContent>
    </Sheet>
  )
}

const plural = (n: number, word: string) => `${count.format(n)} ${word}${n === 1 ? "" : "s"}`

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section>
      <h3 className="mb-2 font-medium">{title}</h3>
      <dl className="flex flex-col gap-1.5">{children}</dl>
    </section>
  )
}

function Line({ name, value, color }: { name: string; value: string; color?: string }) {
  return (
    <div className="flex items-baseline justify-between gap-4">
      <dt className="flex items-center gap-2 text-muted-foreground">
        {color && <span className={cn("size-2 shrink-0 rounded-full", color)} aria-hidden="true" />}
        {name}
      </dt>
      <dd className="text-right">{value}</dd>
    </div>
  )
}
