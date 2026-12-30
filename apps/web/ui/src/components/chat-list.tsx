import { SearchIcon, SquarePenIcon, ZapIcon, type LucideIcon } from "lucide-react"

import { MinyanMark } from "@/components/minyan-mark"
import type { Page } from "@/components/quick-actions"
import { ThemeMenu } from "@/components/theme-menu"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSkeleton,
  useSidebar,
} from "@/components/ui/sidebar"
import type { useChat } from "@/hooks/use-chat"
import type { ChatRow } from "@/lib/api"
import { shortcutLabel, type Shortcut } from "@/lib/shortcuts"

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
  return groups.filter((g) => g.chats.length > 0)
}

export function ChatList({ chat, onPage }: { chat: ReturnType<typeof useChat>; onPage: (page: Page) => void }) {
  const { setOpenMobile } = useSidebar()
  const go = (run: () => void) => () => {
    run()
    setOpenMobile(false)
  }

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

      <SidebarContent>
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
        {byDay(chat.chats ?? []).map((group) => (
          <SidebarGroup key={group.name}>
            <SidebarGroupLabel>{group.name}</SidebarGroupLabel>
            <SidebarGroupContent>
              <SidebarMenu>
                {group.chats.map((c) => (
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
                      <span className="min-w-0 flex-1 truncate">{c.title}</span>
                      {c.id === chat.id && chat.running && <MinyanMark working className="size-4" />}
                    </SidebarMenuButton>
                  </SidebarMenuItem>
                ))}
              </SidebarMenu>
            </SidebarGroupContent>
          </SidebarGroup>
        ))}
      </SidebarContent>

      <SidebarFooter>
        <SidebarMenu>
          <SidebarMenuItem>
            <ThemeMenu />
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
    </Sidebar>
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
