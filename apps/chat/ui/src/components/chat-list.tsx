import * as React from "react"
import { useVirtualizer } from "@tanstack/react-virtual"
import { EllipsisIcon, SearchIcon, SettingsIcon, SquarePenIcon, Trash2Icon, ZapIcon, type LucideIcon } from "lucide-react"

import { MinyanMark } from "@/components/minyan-mark"
import type { Page } from "@/components/quick-actions"
import { ThemeMenu } from "@/components/theme-menu"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuAction,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSkeleton,
  useSidebar,
} from "@/components/ui/sidebar"
import type { useChat } from "@/hooks/use-chat"
import type { ChatRow } from "@/lib/api"
import { shortcutLabel, type Shortcut } from "@/lib/shortcuts"

type Row = { kind: "day"; name: string } | { kind: "chat"; chat: ChatRow }

// byDay splits the list, which is newest first, into the days people think in.
function byDay(chats: ChatRow[]) {
  const today = new Date().setHours(0, 0, 0, 0)
  const daysAgo = (n: number) => new Date(today).setDate(new Date(today).getDate() - n)
  const groups = [
    { name: "Today", since: today },
    { name: "Yesterday", since: daysAgo(1) },
    { name: "Last 7 days", since: daysAgo(7) },
    { name: "Older", since: -Infinity },
  ].map((g) => ({ ...g, chats: [] as ChatRow[] }))
  for (const c of chats) groups.find((g) => c.updated >= g.since)?.chats.push(c)
  return groups.flatMap((g): Row[] =>
    g.chats.length === 0 ? [] : [{ kind: "day", name: g.name }, ...g.chats.map((chat): Row => ({ kind: "chat", chat }))]
  )
}

export function ChatList(props: {
  chat: ReturnType<typeof useChat>
  onPage: (page: Page) => void
  onSettings?: () => void
}) {
  const { chat, onPage, onSettings } = props
  const { setOpenMobile } = useSidebar()
  const go = (run: () => void) => () => {
    run()
    setOpenMobile(false)
  }

  // Only the rows in view are drawn: there can be thousands.
  const scroller = React.useRef<HTMLDivElement>(null)
  const rows = React.useMemo(() => byDay(chat.chats ?? []), [chat.chats])
  const list = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller.current,
    estimateSize: (i) => (rows[i].kind === "day" ? 40 : 32),
    getItemKey: (i) => (rows[i].kind === "day" ? rows[i].name : rows[i].chat.id),
    overscan: 10,
  })
  React.useEffect(() => list.measure(), [rows, list])

  return (
    <Sidebar variant="inset">
      <SidebarHeader className="gap-3">
        <div className="flex h-8 items-center gap-2 px-2">
          <MinyanMark />
          <span className="text-base font-semibold tracking-tight">minyan</span>
        </div>
        <SidebarMenu>
          <SidebarAction icon={SquarePenIcon} name="New chat" shortcut="newChat" onClick={go(chat.newChat)} />
          <SidebarAction icon={SearchIcon} name="Search chats" shortcut="chats" onClick={go(() => onPage("chats"))} />
          <SidebarAction icon={ZapIcon} name="Quick actions" shortcut="actions" onClick={go(() => onPage("actions"))} />
        </SidebarMenu>
      </SidebarHeader>

      <SidebarContent ref={scroller}>
        {chat.chats === null && (
          <SidebarGroup>
            <SidebarMenu aria-label="Loading chats">
              {[0, 1, 2, 3].map((i) => (
                <SidebarMenuItem key={i}>
                  <SidebarMenuSkeleton />
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroup>
        )}
        {chat.chats?.length === 0 && (
          <p className="px-4 py-2 text-sm text-muted-foreground">Chats you start are saved here.</p>
        )}
        <div className="relative mx-2 shrink-0" role="list" aria-label="Chats" style={{ height: list.getTotalSize() }}>
          {list.getVirtualItems().map(({ key, index, start, size }) => {
            const row = rows[index]
            return (
              <div key={key} className="absolute inset-x-0 top-0" style={{ height: size, transform: `translateY(${start}px)` }}>
                {row.kind === "day" ? (
                  <SidebarGroupLabel className="h-full items-end pb-1.5">{row.name}</SidebarGroupLabel>
                ) : (
                  <ChatLink chat={chat} row={row.chat} onOpen={() => setOpenMobile(false)} />
                )}
              </div>
            )
          })}
        </div>
      </SidebarContent>

      <SidebarFooter>
        <SidebarMenu>
          {onSettings && (
            <SidebarMenuItem>
              <SidebarMenuButton onClick={go(onSettings)}>
                <SettingsIcon />
                <span className="flex-1">Settings</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          )}
          <SidebarMenuItem>
            <ThemeMenu />
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
    </Sidebar>
  )
}

function ChatLink({ chat, row, onOpen }: { chat: ReturnType<typeof useChat>; row: ChatRow; onOpen: () => void }) {
  const active = row.id === chat.id
  const busy = active && chat.running
  return (
    <div role="listitem" className="group/menu-item relative">
      <SidebarMenuButton
        isActive={active}
        aria-current={active || undefined}
        title={row.title}
        className="pr-8"
        onClick={() => {
          void chat.open(row.id)
          onOpen()
        }}
      >
        <span className="min-w-0 flex-1 truncate">{row.title}</span>
        {busy && <MinyanMark working className="size-4" />}
      </SidebarMenuButton>
      {!busy && (
        <DropdownMenu>
          <DropdownMenuTrigger render={<SidebarMenuAction showOnHover aria-label={`More for ${row.title}`} />}>
            <EllipsisIcon />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-40">
            <DropdownMenuItem variant="destructive" onClick={() => void chat.remove(row.id)}>
              <Trash2Icon />
              Delete for good
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </div>
  )
}

function SidebarAction(props: { icon: LucideIcon; name: string; shortcut: Shortcut; onClick: () => void }) {
  return (
    <SidebarMenuItem>
      <SidebarMenuButton onClick={props.onClick}>
        <props.icon />
        <span className="flex-1">{props.name}</span>
        <kbd className="font-sans text-xs text-muted-foreground max-md:hidden">{shortcutLabel(props.shortcut)}</kbd>
      </SidebarMenuButton>
    </SidebarMenuItem>
  )
}
