import * as React from "react"
import { ChartNoAxesColumnIcon, CircleAlertIcon, ClockIcon, CornerDownRightIcon, SquarePenIcon } from "lucide-react"
import { cn } from "cn"

import { Approval } from "@/components/approval"
import { Attachments } from "@/components/attachments"
import { ChatList } from "@/components/chat-list"
import { CompactionMarker } from "@/components/compaction-marker"
import { CopyButton } from "@/components/copy-button"
import { Markdown } from "@/components/markdown"
import { MinyanMark } from "@/components/minyan-mark"
import { PromptInput } from "@/components/prompt-input"
import { QuickActions, type Page } from "@/components/quick-actions"
import { Steps } from "@/components/steps"
import { SessionSummary } from "@/components/session-summary"
import { Settings } from "@/components/settings"
import { Bubble, BubbleContent } from "@/components/ui/bubble"
import { Button } from "@/components/ui/button"
import { Marker, MarkerContent } from "@/components/ui/marker"
import { Message as ChatMessage, MessageContent, MessageFooter } from "@/components/ui/message"
import {
  MessageScroller,
  MessageScrollerButton,
  MessageScrollerContent,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageScrollerViewport,
} from "@/components/ui/message-scroller"
import { SidebarInset, SidebarProvider, SidebarTrigger, useSidebar } from "@/components/ui/sidebar"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useChat } from "@/hooks/use-chat"
import { api, type Message } from "@/lib/api"
import { contextUsed, filesOf, lastQuestion, sessionOf, toItems, totalOf, typedIn, type Attached, type Block, type Item } from "@/lib/transcript"

const compactCount = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 })

export function App() {
  const chat = useChat()
  const [page, setPage] = React.useState<Page | null>(null)
  const [settings, setSettings] = React.useState(false)
  const used = React.useMemo(() => contextUsed(chat.messages), [chat.messages])
  const [summary, setSummary] = React.useState(false)
  // A reply can name a dated version of the model that was asked for.
  const modelName = React.useCallback(
    (id: string) =>
      (
        chat.models.find((m) => m.id === id) ??
        chat.models.find((m) => id.startsWith(m.id + "-")) ??
        // Replies name the model without the connection it came from.
        chat.models.find((m) => m.id.endsWith("/" + id))
      )?.name ?? id,
    [chat.models]
  )
  const session = React.useMemo(() => sessionOf(chat.messages, modelName), [chat.messages, modelName])
  const first = chat.messages.find((m) => m.role === "user")
  const title =
    chat.chats?.find((c) => c.id === chat.id)?.title ??
    (first && (typedIn(first) || filesOf(first).map((f) => f.name).join(" ")))
  const empty = chat.id === null && !chat.running

  React.useEffect(() => {
    document.title = title ? `${title} | minyan` : "minyan"
  }, [title])

  // The desktop app has one page and no address bar: a link opened in it would replace the chat.
  React.useEffect(() => {
    if (!chat.page.native) return
    const { open } = window
    // Links in replies show where they go first, and then open like this.
    window.open = (url) => {
      if (url) void api.openLink(String(url)).catch(() => {})
      return null
    }
    const onClick = (e: MouseEvent) => {
      const link = e.target instanceof Element ? e.target.closest<HTMLAnchorElement>("a[href]") : null
      if (!link || link.origin === location.origin) return
      e.preventDefault()
      void api.openLink(link.href).catch(() => {})
    }
    addEventListener("click", onClick, true)
    addEventListener("auxclick", onClick, true)
    return () => {
      window.open = open
      removeEventListener("click", onClick, true)
      removeEventListener("auxclick", onClick, true)
    }
  }, [chat.page.native])

  const openSettings = chat.page.settings ? () => setSettings(true) : undefined

  return (
    <SidebarProvider className="h-dvh">
      <ChatList chat={chat} onPage={setPage} onSettings={openSettings} />
      <QuickActions chat={chat} page={page} onPage={setPage} onSummary={() => setSummary(true)} onSettings={openSettings} />
      <SessionSummary
        open={summary}
        onOpen={setSummary}
        session={session}
        contextUsed={used}
        contextWindow={chat.contextWindow}
      />
      <Settings
        open={settings}
        onClose={() => {
          setSettings(false)
          void chat.refreshModels()
        }}
      />
      <SidebarInset className="min-h-0 min-w-0 overflow-hidden">
        <Header title={title ?? (empty ? "" : "New chat")} onNew={chat.newChat}>
          {!empty && (
            <Button
              variant="ghost"
              size="sm"
              className="ml-auto shrink-0 font-normal text-muted-foreground tabular-nums"
              title="Session summary"
              aria-label={`Session summary: ${totalOf(session.total)} tokens`}
              onClick={() => setSummary(true)}
            >
              <ChartNoAxesColumnIcon />
              {compactCount.format(totalOf(session.total))} tokens
            </Button>
          )}
        </Header>

        <div className="flex min-h-0 grow basis-0 flex-col justify-end">
          {empty ? (
            <div className="mx-auto flex w-full max-w-3xl flex-col items-center gap-3 px-4 pb-8 text-center">
              <MinyanMark className="size-12" />
              <h2 className="text-3xl font-semibold tracking-tight text-balance">{chat.page.title}</h2>
              {chat.noModels && openSettings ? (
                <>
                  <p className="max-w-md text-muted-foreground text-pretty">
                    First choose a model: from a vendor you have an API key for, or one that runs on this computer.
                  </p>
                  <Button onClick={openSettings}>Set up a model</Button>
                </>
              ) : (
                chat.page.text && <p className="max-w-md text-muted-foreground text-pretty">{chat.page.text}</p>
              )}
            </div>
          ) : (
            // A new key per conversation opened: it starts at its end, not where the last one was.
            <Transcript key={chat.view} chat={chat} modelName={modelName} />
          )}
        </div>

        {/* Always at the same place in the tree, so what is typed survives the move to the bottom. */}
        <div className="mx-auto w-full max-w-3xl px-4 pb-4">
          {chat.asking.map((ask) => (
            <Approval key={ask.id} ask={ask} onAnswer={(allow, always) => chat.answer(ask, allow, always)} />
          ))}
          {chat.notice && (
            <p role="alert" className="flex items-start gap-2 pb-3 text-sm wrap-anywhere text-destructive">
              <CircleAlertIcon className="mt-0.5 size-4 shrink-0" />
              {chat.notice}
            </p>
          )}
          <PromptInput
            key={chat.view}
            models={chat.models}
            model={chat.model}
            running={chat.running}
            sending={chat.sending}
            changingModel={chat.changingModel}
            contextUsed={used}
            contextWindow={chat.contextWindow}
            onModel={chat.changeModel}
            onSend={chat.send}
            onStop={chat.stop}
          />
        </div>

        {/* Holds the composer in the middle of an empty page, and lets it go with the first message. */}
        <div
          className={cn(
            "basis-0 transition-[flex-grow] duration-500 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none",
            empty ? "min-h-fit grow" : "grow-0"
          )}
        >
          {empty && (
            <div className="mx-auto flex w-full max-w-3xl flex-col items-start gap-1 px-4 pb-4">
              {(chat.page.suggestions ?? []).map((text) => (
                <Button
                  key={text}
                  variant="ghost"
                  disabled={chat.model === ""}
                  className="h-auto max-w-full justify-start gap-3 py-2 text-left font-normal whitespace-normal text-muted-foreground"
                  onClick={() => void chat.send(text)}
                >
                  <CornerDownRightIcon className="text-primary" />
                  {text}
                </Button>
              ))}
            </div>
          )}
        </div>
      </SidebarInset>
    </SidebarProvider>
  )
}

const batch = 60

// Transcript draws the end of the conversation, and more as you scroll up: a long one has thousands of
// rows. While a reply is written only the last exchange is worked out and drawn again.
function Transcript({ chat, modelName }: { chat: ReturnType<typeof useChat>; modelName: (id: string) => string }) {
  const { messages, live, running, compacting } = chat
  const split = lastQuestion(messages)
  const settled = React.useRef<{ split: number; last?: Message; items: Item[] }>({ split: -1, items: [] })
  if (settled.current.split !== split || settled.current.last !== messages[split]) {
    settled.current = { split, last: messages[split], items: toItems(messages, [], false, false, 0, split) }
  }
  const tail = React.useMemo(
    () => toItems(messages, live, running, compacting, split),
    [messages, live, running, compacting, split]
  )
  const items = [...settled.current.items, ...tail]
  // Counted from the start, so that rows don't leave the top as new ones come.
  const [from, setFrom] = React.useState<number | null>(null)
  if (from === null && items.length > 0) setFrom(Math.max(0, items.length - batch))
  const start = from ?? 0

  return (
    <MessageScrollerProvider autoScroll defaultScrollPosition="end">
      <MessageScroller>
        <MessageScrollerViewport
          preserveScrollOnPrepend
          onScroll={(e) => {
            if (start > 0 && e.currentTarget.scrollTop < 800) setFrom(Math.max(0, start - batch))
          }}
        >
          <MessageScrollerContent aria-busy={running} className="mx-auto max-w-3xl gap-4 px-4 pt-4 pb-10">
            {items.slice(start).map((item, i) => (
              <MessageScrollerItem key={item.id} messageId={item.id} scrollAnchor={item.kind === "user"}>
                <Row item={item} modelName={modelName} active={running && start + i === items.length - 1} />
              </MessageScrollerItem>
            ))}
            {chat.queued.map((m) => (
              <MessageScrollerItem key={m.id} messageId={m.id!}>
                <ChatMessage align="end">
                  <MessageContent className="gap-1">
                    <UserMessage text={typedIn(m)} files={filesOf(m)} className="opacity-60" />
                    <MessageFooter className="gap-1.5 px-0 font-normal" role="status">
                      <ClockIcon className="size-3" />
                      Waiting for the model's next step
                    </MessageFooter>
                  </MessageContent>
                </ChatMessage>
              </MessageScrollerItem>
            ))}
          </MessageScrollerContent>
        </MessageScrollerViewport>
        <MessageScrollerButton />
      </MessageScroller>
    </MessageScrollerProvider>
  )
}

function Header({ title, onNew, children }: { title: string; onNew: () => void; children?: React.ReactNode }) {
  const { state, isMobile } = useSidebar()
  return (
    <header className="flex h-12 shrink-0 items-center gap-1 px-2">
      <SidebarTrigger />
      {(isMobile || state === "collapsed") && (
        <Tooltip>
          <TooltipTrigger
            aria-label="New chat"
            render={<Button variant="ghost" size="icon-sm" />}
            onClick={onNew}
          >
            <SquarePenIcon />
          </TooltipTrigger>
          <TooltipContent side="bottom">New chat</TooltipContent>
        </Tooltip>
      )}
      <h1 className="truncate px-1 text-sm font-medium">{title}</h1>
      {children}
    </header>
  )
}

function UserMessage({ text, files, className }: { text: string; files: Attached[]; className?: string }) {
  return (
    <>
      {files.length > 0 && <Attachments files={files} className={cn("max-w-[80%] justify-end pb-1", className)} />}
      {text && (
        <Bubble align="end" variant="tinted" className={className}>
          <BubbleContent className="rounded-2xl rounded-br-md px-4 py-2.5 text-[0.9375rem] whitespace-pre-wrap">
            {text}
          </BubbleContent>
        </Bubble>
      )}
    </>
  )
}

type RowProps = { item: Item; modelName: (id: string) => string; active: boolean }

const Row = React.memo(function Row({ item, modelName, active }: RowProps) {
  switch (item.kind) {
    case "user":
      return (
        <ChatMessage align="end">
          <MessageContent className="gap-1">
            <UserMessage text={item.text} files={item.files} />
            <Footer text={item.text} time={item.time} />
          </MessageContent>
        </ChatMessage>
      )
    case "model":
      return (
        <Marker variant="separator">
          <MarkerContent>{item.first ? modelName(item.model) : `Changed to ${modelName(item.model)}`}</MarkerContent>
        </Marker>
      )
    case "compaction":
      return <CompactionMarker running={item.running} summary={item.summary} />
    case "agent": {
      const text = item.blocks.flatMap((b) => (b.kind === "text" ? [b.text] : [])).join("\n\n")
      return (
        <ChatMessage>
          <MessageContent className="gap-3 text-[0.9375rem]">
            {item.blocks.map((block, i) => (
              <AgentBlock key={i} block={block} />
            ))}
            {!active && text && <Footer text={text} time={item.time} />}
          </MessageContent>
        </ChatMessage>
      )
    }
  }
})

const clock = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" })

// Footer shows on hover and keyboard focus, and always where there is no hover.
function Footer({ text, time }: { text: string; time?: number }) {
  return (
    <MessageFooter className="gap-1 px-0 font-normal transition-opacity group-focus-within/message:opacity-100 group-hover/message:opacity-100 [@media(hover:hover)]:opacity-0">
      {text && <CopyButton text={text} />}
      {time ? <time dateTime={new Date(time).toISOString()}>{clock.format(time)}</time> : null}
    </MessageFooter>
  )
}

function AgentBlock({ block }: { block: Block }) {
  switch (block.kind) {
    case "steps":
      return <Steps steps={block.steps} />
    case "text":
      return <Markdown streaming={block.streaming}>{block.text}</Markdown>
    case "problem":
      return (
        <p className="flex items-start gap-2 text-sm wrap-anywhere text-destructive">
          <CircleAlertIcon className="mt-0.5 size-4 shrink-0" />
          {block.text}
        </p>
      )
  }
}
