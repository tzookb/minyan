import * as React from "react"
import { ArrowUpIcon, CornerDownRightIcon, LayoutDashboardIcon, PencilLineIcon, SearchIcon, SquareIcon } from "lucide-react"

import { MinyanMark } from "@/components/minyan-mark"
import { Bubble, BubbleContent } from "@/components/ui/bubble"
import { Button } from "@/components/ui/button"
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupTextarea } from "@/components/ui/input-group"
import { Message, MessageContent } from "@/components/ui/message"
import {
  MessageScroller,
  MessageScrollerButton,
  MessageScrollerContent,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageScrollerViewport,
} from "@/components/ui/message-scroller"
import { Trace, TraceDescription, TraceIcon, TraceLine, TraceTitle } from "@/components/ui/trace"
import type { Workspace } from "@/hooks/use-workspace"
import type { Item, Step } from "@/lib/api"

export function Chat({ workspace }: { workspace: Workspace }) {
  const { chat, running, session, ask, stop } = workspace
  const waiting = running && chat.at(-1)?.kind === "user"
  return (
    <div className="flex h-full min-h-0 flex-col">
      <MessageScrollerProvider autoScroll defaultScrollPosition="end">
        <MessageScroller className="flex-1">
          <MessageScrollerViewport>
            <MessageScrollerContent aria-busy={running} className="gap-4 px-4 pt-4 pb-6">
              {chat.map((item, i) => (
                <MessageScrollerItem key={i} messageId={String(i)} scrollAnchor={item.kind === "user"}>
                  <ChatItem item={item} />
                </MessageScrollerItem>
              ))}
              {waiting && (
                <MessageScrollerItem messageId="waiting">
                  <TraceLine status="running">
                    <TraceIcon>
                      <MinyanMark working className="size-4" />
                    </TraceIcon>
                    <TraceTitle>Thinking</TraceTitle>
                  </TraceLine>
                </MessageScrollerItem>
              )}
            </MessageScrollerContent>
          </MessageScrollerViewport>
          <MessageScrollerButton />
        </MessageScroller>
      </MessageScrollerProvider>

      <div className="grid gap-3 px-4 pb-4">
        <Suggestions prompts={session?.suggestions ?? []} started={chat.length > 0} busy={running} onAsk={ask} />
        <PromptInput key={session?.id} running={running} onAsk={ask} onStop={stop} />
      </div>
    </div>
  )
}

function ChatItem({ item }: { item: Item }) {
  switch (item.kind) {
    case "user":
      return (
        <Message align="end">
          <MessageContent>
            <Bubble align="end" variant="tinted">
              <BubbleContent className="rounded-2xl rounded-br-md px-4 py-2.5 text-[0.9375rem] text-pretty whitespace-pre-wrap">{item.text}</BubbleContent>
            </Bubble>
          </MessageContent>
        </Message>
      )
    case "step":
      return <StepLine {...item} />
    default:
      return (
        <Message>
          <MessageContent>
            <Bubble variant={item.kind === "error" ? "destructive" : "ghost"}>
              <BubbleContent className="text-[0.9375rem] whitespace-pre-wrap">{item.text}</BubbleContent>
            </Bubble>
          </MessageContent>
        </Message>
      )
  }
}

const tools: Record<string, { icon: typeof SearchIcon; running: string; done: string }> = {
  show_view: { icon: LayoutDashboardIcon, running: "Building", done: "Built" },
  update_record: { icon: PencilLineIcon, running: "Saving", done: "Saved" },
  find_records: { icon: SearchIcon, running: "Reading", done: "Read" },
}

function StepLine({ tool, label, status }: Step) {
  const { icon: Icon, running, done } = tools[tool] ?? { icon: SearchIcon, running: tool, done: tool }
  return (
    <Trace>
      <TraceLine status={status === "done" ? undefined : status}>
        <TraceIcon>{status === "running" ? <MinyanMark working className="size-4" /> : <Icon />}</TraceIcon>
        <TraceTitle>
          <span className="font-medium">{status === "done" ? done : running}</span> {label ?? (tool === "show_view" ? "a view" : "")}
        </TraceTitle>
        {status === "error" && <TraceDescription className="text-destructive">Failed</TraceDescription>}
      </TraceLine>
    </Trace>
  )
}

// Suggestions are a list to start with, and one row that scrolls once the chat needs the space.
function Suggestions(props: { prompts: string[]; started: boolean; busy: boolean; onAsk: (text: string) => void }) {
  if (props.started) {
    return (
      <div className="-mx-4 flex scrollbar-none gap-2 overflow-x-auto px-4 py-1">
        {props.prompts.map((p) => (
          <Button key={p} variant="outline" className="h-9 rounded-full px-3.5 font-normal" disabled={props.busy} onClick={() => props.onAsk(p)}>
            {p}
          </Button>
        ))}
      </div>
    )
  }
  return (
    <div className="grid gap-1">
      {props.prompts.map((p) => (
        <Button
          key={p}
          variant="ghost"
          className="h-auto min-h-10 justify-start gap-3 py-2 text-left font-normal whitespace-normal text-muted-foreground"
          disabled={props.busy}
          onClick={() => props.onAsk(p)}
        >
          <CornerDownRightIcon className="text-primary" />
          {p}
        </Button>
      ))}
    </div>
  )
}

function PromptInput({ running, onAsk, onStop }: { running: boolean; onAsk: (text: string) => void; onStop: () => void }) {
  const [text, setText] = React.useState("")
  function submit(e: React.FormEvent) {
    e.preventDefault()
    if (running || !text.trim()) return
    onAsk(text.trim())
    setText("")
  }
  return (
    <form onSubmit={submit}>
      <InputGroup className="rounded-2xl bg-card shadow-[0_2px_4px_-2px_rgb(8_36_48/0.12),0_12px_32px_-12px_rgb(8_36_48/0.22)] dark:bg-card">
        <InputGroupTextarea
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder="Ask for a view"
          aria-label="Ask for a view"
          rows={1}
          className="max-h-40 min-h-12 px-4 pt-3.5 text-base md:text-[0.9375rem]"
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault()
              e.currentTarget.form?.requestSubmit()
            }
          }}
        />
        <InputGroupAddon align="inline-end" className="self-end pr-2">
          {running ? (
            <InputGroupButton variant="default" size="icon-sm" className="rounded-xl" aria-label="Stop" onClick={onStop}>
              <SquareIcon className="fill-current" />
            </InputGroupButton>
          ) : (
            <InputGroupButton
              type="submit"
              variant="default"
              size="icon-sm"
              className="rounded-xl transition-opacity aria-disabled:opacity-40"
              aria-label="Send"
              aria-disabled={!text.trim()}
            >
              <ArrowUpIcon />
            </InputGroupButton>
          )}
        </InputGroupAddon>
      </InputGroup>
    </form>
  )
}
