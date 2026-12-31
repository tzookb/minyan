import { BriefcaseBusinessIcon, HouseIcon, UserIcon } from "lucide-react"

import { Canvas } from "@/components/canvas"
import { Chat } from "@/components/chat"
import { MinyanMark } from "@/components/minyan-mark"
import { ThemeMenu } from "@/components/theme-menu"
import { Badge } from "@/components/ui/badge"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar"
import { useWorkspace, type Workspace } from "@/hooks/use-workspace"

const icons: Record<string, typeof HouseIcon> = { Business: BriefcaseBusinessIcon, Deal: HouseIcon, Customer: UserIcon }

export function App() {
  const workspace = useWorkspace()
  const { session } = workspace
  return (
    <SidebarProvider className="h-dvh">
      <Sessions workspace={workspace} />
      <SidebarInset className="min-h-0 min-w-0 overflow-hidden lg:flex-row">
        <main className="flex min-h-0 min-w-0 flex-1 flex-col">
          <header className="flex h-12 shrink-0 items-center gap-2 px-2">
            <SidebarTrigger />
            <h1 className="truncate text-sm font-medium">{session?.name}</h1>
            {session && session.type !== "Business" && <Badge variant="secondary">{session.type}</Badge>}
          </header>
          <div className="min-h-0 flex-1 overflow-y-auto">
            <Canvas workspace={workspace} />
          </div>
        </main>
        <aside aria-label="Chat" className="h-[44dvh] shrink-0 border-t lg:h-auto lg:w-96 lg:border-t-0 lg:border-l">
          {/* A new key per session: its chat starts at the end, not where the last one was. */}
          <Chat key={session?.id} workspace={workspace} />
        </aside>
      </SidebarInset>
    </SidebarProvider>
  )
}

function Sessions({ workspace }: { workspace: Workspace }) {
  const { sessions, session, running, open } = workspace
  const { setOpenMobile } = useSidebar()
  const types = [...new Set(sessions.map((s) => s.type))]
  return (
    <Sidebar>
      <SidebarHeader>
        <div className="flex h-8 items-center gap-2 px-2 font-semibold">
          <MinyanMark />
          Workspace
        </div>
      </SidebarHeader>
      <SidebarContent>
        {types.map((type) => (
          <SidebarGroup key={type}>
            <SidebarGroupLabel>{type}</SidebarGroupLabel>
            <SidebarGroupContent>
              <SidebarMenu>
                {sessions
                  .filter((s) => s.type === type)
                  .map((s) => {
                    const Icon = icons[s.type] ?? UserIcon
                    return (
                      <SidebarMenuItem key={s.id}>
                        <SidebarMenuButton
                          isActive={s === session}
                          disabled={running}
                          onClick={() => {
                            setOpenMobile(false)
                            void open(s.id)
                          }}
                        >
                          <Icon />
                          <span>{s.name}</span>
                        </SidebarMenuButton>
                      </SidebarMenuItem>
                    )
                  })}
              </SidebarMenu>
            </SidebarGroupContent>
          </SidebarGroup>
        ))}
      </SidebarContent>
      <SidebarFooter>
        <ThemeMenu />
      </SidebarFooter>
    </Sidebar>
  )
}
