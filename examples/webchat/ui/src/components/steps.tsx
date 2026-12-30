import * as React from "react"
import { CircleCheckIcon, LightbulbIcon, SearchIcon, WrenchIcon } from "lucide-react"

import { MinyanMark } from "@/components/minyan-mark"
import { CodeBlock, CodeBlockContent } from "@/components/ui/code-block"
import {
  Trace,
  TraceCollapsible,
  TraceCollapsibleContent,
  TraceCollapsibleTrigger,
  TraceDescription,
  TraceIcon,
  TraceLine,
  TraceTitle,
} from "@/components/ui/trace"
import type { Step } from "@/lib/transcript"

// Steps is what the agent did on the way to its answer. It is open while the agent is at it, and
// folds into one line when it moves on.
export function Steps({ steps }: { steps: Step[] }) {
  const [open, setOpen] = React.useState<boolean>() // until clicked: open while working
  const working = steps.some((s) => (s.kind === "tool" ? s.status === "running" : s.running))
  const rows = steps.map((step, i) =>
    step.kind === "reasoning" ? <ReasoningRow key={i} {...step} /> : <ToolRow key={i} {...step} />
  )
  if (steps.length === 1) return <Trace>{rows}</Trace>

  const tools = steps.filter((s) => s.kind === "tool" && s.name !== "tool_search")
  const failed = steps.filter((s) => s.kind === "tool" && s.status === "error").length
  const used = tools.length === 1 ? "Used 1 tool" : `Used ${tools.length} tools`
  return (
    <TraceCollapsible open={open ?? working} onOpenChange={setOpen}>
      <TraceCollapsibleTrigger>
        <TraceLine status={working ? "running" : undefined}>
          <TraceIcon>{working ? <MinyanMark working className="size-4" /> : <CircleCheckIcon />}</TraceIcon>
          <TraceTitle>{working ? "Working on it" : tools.length > 0 ? used : "Thought it through"}</TraceTitle>
          {failed > 0 && <TraceDescription>{failed} failed</TraceDescription>}
        </TraceLine>
      </TraceCollapsibleTrigger>
      <TraceCollapsibleContent>
        <Trace>{rows}</Trace>
      </TraceCollapsibleContent>
    </TraceCollapsible>
  )
}

function ReasoningRow({ text, running }: Extract<Step, { kind: "reasoning" }>) {
  const [open, setOpen] = React.useState<boolean>() // until clicked: open while it is written
  const line = (
    <TraceLine status={running ? "running" : undefined}>
      <TraceIcon>{running ? <MinyanMark working className="size-4" /> : <LightbulbIcon />}</TraceIcon>
      <TraceTitle>{running ? "Thinking" : "Thought"}</TraceTitle>
    </TraceLine>
  )
  if (!text) return line
  return (
    <TraceCollapsible open={open ?? running} onOpenChange={setOpen}>
      <TraceCollapsibleTrigger>{line}</TraceCollapsibleTrigger>
      <TraceCollapsibleContent className="text-sm whitespace-pre-wrap">{text}</TraceCollapsibleContent>
    </TraceCollapsible>
  )
}

function ToolRow({ name, input, status, result }: Extract<Step, { kind: "tool" }>) {
  const search = name === "tool_search"
  const args = Object.values(input)
    .map((value) => (typeof value === "string" ? value : JSON.stringify(value)))
    .join(", ")
  const words = name.replaceAll("_", " ")
  const line = (
    <TraceLine status={status === "done" ? undefined : status}>
      <TraceIcon>{search ? <SearchIcon /> : <WrenchIcon />}</TraceIcon>
      <TraceTitle>
        {search ? (
          `Look for tools: ${input.query ?? ""}`
        ) : (
          <>
            <span className="font-medium">{words.charAt(0).toUpperCase() + words.slice(1)}</span> {args}
          </>
        )}
      </TraceTitle>
      {status === "error" && <TraceDescription className="text-destructive">Failed</TraceDescription>}
    </TraceLine>
  )
  if (!result) return line
  return (
    <TraceCollapsible>
      <TraceCollapsibleTrigger>{line}</TraceCollapsibleTrigger>
      <TraceCollapsibleContent>
        <CodeBlock size="sm">
          <CodeBlockContent wrap className="max-h-64">
            {result}
          </CodeBlockContent>
        </CodeBlock>
      </TraceCollapsibleContent>
    </TraceCollapsible>
  )
}
