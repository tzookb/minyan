import * as React from "react"
import { SquarePenIcon } from "lucide-react"

import { Markdown } from "@/components/markdown"
import { PromptInput } from "@/components/prompt-input"
import { Steps } from "@/components/steps"
import { Bubble, BubbleContent } from "@/components/ui/bubble"
import { Button } from "@/components/ui/button"
import { Marker, MarkerContent } from "@/components/ui/marker"
import { Message, MessageContent } from "@/components/ui/message"
import {
  MessageScroller,
  MessageScrollerButton,
  MessageScrollerContent,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageScrollerViewport,
} from "@/components/ui/message-scroller"
import {
  Sidebar,
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar"
import { useChat } from "@/hooks/use-chat"
import { toItems, type Block } from "@/lib/transcript"

const suggestions = [
  "Do I need an umbrella in Lisbon right now?",
  "Plan me an afternoon in Kyoto: a museum, then dinner",
  "What time is it in Oslo, and how clean is the air?",
]

export function App() {
  const chat = useChat()
  const items = React.useMemo(
    () => toItems(chat.messages, chat.live, chat.running),
    [chat.messages, chat.live, chat.running]
  )
  const modelName = (id: string) => chat.models.find((m) => m.id === id)?.name ?? id
  const title = chat.chats.find((c) => c.id === chat.id)?.title
  const empty = chat.id === null && !chat.running

  return (
    <SidebarProvider className="h-dvh">
      <ChatList chat={chat} />
      <SidebarInset className="min-h-0 min-w-0">
        <header className="flex h-12 shrink-0 items-center gap-2 px-3">
          <SidebarTrigger />
          <h1 className="truncate text-sm font-medium">{title ?? "New conversation"}</h1>
        </header>

        <div className="min-h-0 flex-1">
          {empty ? (
            <div className="mx-auto flex h-full max-w-3xl flex-col justify-end gap-4 px-4 pb-4">
              <div className="flex flex-col gap-1">
                <p className="text-xl font-medium">What do you want to know?</p>
                <p className="text-sm text-muted-foreground">
                  You can change the model at any point. The next one carries on the same conversation.
                </p>
              </div>
              <div className="flex flex-wrap gap-2">
                {suggestions.map((s) => (
                  <Button key={s} variant="outline" size="sm" onClick={() => void chat.send(s)}>
                    {s}
                  </Button>
                ))}
              </div>
            </div>
          ) : (
            // A new key per conversation opened: it starts at its end, not where the last one was.
            <MessageScrollerProvider key={chat.view} autoScroll defaultScrollPosition="end">
              <MessageScroller>
                <MessageScrollerViewport>
                  <MessageScrollerContent aria-busy={chat.running} className="mx-auto max-w-3xl px-4 pt-2 pb-8">
                    {items.map((item) => (
                      <MessageScrollerItem
                        key={item.id}
                        messageId={item.id}
                        scrollAnchor={item.kind === "user"}
                      >
                        {item.kind === "user" && (
                          <Message align="end">
                            <MessageContent>
                              <Bubble align="end" variant="muted">
                                <BubbleContent className="whitespace-pre-wrap">{item.text}</BubbleContent>
                              </Bubble>
                            </MessageContent>
                          </Message>
                        )}
                        {item.kind === "model" && (
                          <Marker variant="separator">
                            <MarkerContent>
                              {item.first ? modelName(item.model) : `Changed to ${modelName(item.model)}`}
                            </MarkerContent>
                          </Marker>
                        )}
                        {item.kind === "agent" && (
                          <Message>
                            <MessageContent className="gap-3">
                              {item.blocks.map((block, i) => (
                                <AgentBlock key={i} block={block} />
                              ))}
                            </MessageContent>
                          </Message>
                        )}
                      </MessageScrollerItem>
                    ))}
                  </MessageScrollerContent>
                </MessageScrollerViewport>
                <MessageScrollerButton />
              </MessageScroller>
            </MessageScrollerProvider>
          )}
        </div>

        <div className="mx-auto w-full max-w-3xl px-4 pb-4">
          {chat.notice && (
            <p role="alert" className="pb-2 text-sm wrap-anywhere text-destructive">
              {chat.notice}
            </p>
          )}
          <PromptInput
            key={chat.view}
            models={chat.models}
            model={chat.model}
            running={chat.running}
            changingModel={chat.changingModel}
            onModel={chat.changeModel}
            onSend={chat.send}
            onStop={chat.stop}
          />
        </div>
      </SidebarInset>
    </SidebarProvider>
  )
}

function AgentBlock({ block }: { block: Block }) {
  switch (block.kind) {
    case "steps":
      return <Steps steps={block.steps} />
    case "text":
      return <Markdown streaming={block.streaming}>{block.text}</Markdown>
    case "problem":
      return <p className="text-destructive">{block.text}</p>
  }
}

function ChatList({ chat }: { chat: ReturnType<typeof useChat> }) {
  const { setOpenMobile } = useSidebar()
  return (
    <Sidebar>
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton
              onClick={() => {
                chat.newChat()
                setOpenMobile(false)
              }}
            >
              <SquarePenIcon />
              New conversation
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        <SidebarGroup>
          <SidebarGroupContent>
            <SidebarMenu>
              {chat.chats.map((c) => (
                <SidebarMenuItem key={c.id}>
                  <SidebarMenuButton
                    isActive={c.id === chat.id}
                    aria-current={c.id === chat.id || undefined}
                    title={c.title}
                    onClick={() => {
                      void chat.open(c.id)
                      setOpenMobile(false)
                    }}
                  >
                    <span>{c.title}</span>
                  </SidebarMenuButton>
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      </SidebarContent>
    </Sidebar>
  )
}
