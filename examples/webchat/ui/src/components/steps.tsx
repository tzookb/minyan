import * as React from "react"
import { CircleCheckIcon, SearchIcon, WrenchIcon } from "lucide-react"

import { CodeBlock, CodeBlockContent } from "@/components/ui/code-block"
import { Spinner } from "@/components/ui/spinner"
import {
  Trace,
  TraceCollapsible,
  TraceCollapsibleContent,
  TraceCollapsibleTrigger,
  TraceIcon,
  TraceLine,
  TraceTitle,
} from "@/components/ui/trace"
import type { Step } from "@/lib/transcript"

// Steps is the Reasoning and Tool patterns of AI Elements in one trace.
export function Steps({ steps }: { steps: Step[] }) {
  return (
    <Trace>
      {steps.map((step, i) =>
        step.kind === "reasoning" ? <ReasoningRow key={i} {...step} /> : <ToolRow key={i} {...step} />
      )}
    </Trace>
  )
}

function ReasoningRow({ text, running }: Extract<Step, { kind: "reasoning" }>) {
  const [open, setOpen] = React.useState<boolean>() // until clicked: open while it is written
  const line = (
    <TraceLine status={running ? "running" : undefined}>
      <TraceIcon>{running ? <Spinner /> : <CircleCheckIcon />}</TraceIcon>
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
  const args = Object.entries(input)
    .map(([key, value]) => `${key}: ${typeof value === "string" ? value : JSON.stringify(value)}`)
    .join(", ")
  const verb = { running: "Running", done: "Used", error: "Failed to run" }[status]
  const line = (
    <TraceLine status={status === "done" ? undefined : status}>
      <TraceIcon>{search ? <SearchIcon /> : <WrenchIcon />}</TraceIcon>
      <TraceTitle>
        {search ? (
          `Looked for a tool: ${input.query ?? ""}`
        ) : (
          <>
            {verb} <span className="font-medium">{name}</span> {args}
          </>
        )}
      </TraceTitle>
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
