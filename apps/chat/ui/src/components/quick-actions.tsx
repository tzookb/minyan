import * as React from "react"
import { Dialog } from "@base-ui/react/dialog"
import {
  ArrowLeftIcon,
  ChartNoAxesColumnIcon,
  CheckIcon,
  CpuIcon,
  MessageSquareIcon,
  PanelLeftIcon,
  PaperclipIcon,
  SearchIcon,
  SettingsIcon,
  SquarePenIcon,
  SunMoonIcon,
  type LucideIcon,
} from "lucide-react"
import { cn } from "cn"

import { Button } from "@/components/ui/button"
import { useSidebar } from "@/components/ui/sidebar"
import type { useChat } from "@/hooks/use-chat"
import { matches, shortcutLabel, type Shortcut } from "@/lib/shortcuts"
import { setTheme, themes, useTheme } from "@/lib/theme"

export type Page = "actions" | "chats" | "model" | "theme"

const pages: Record<Page, { title: string; placeholder: string }> = {
  actions: { title: "Quick actions", placeholder: "Type an action or a chat" },
  chats: { title: "Search chats", placeholder: "Search chats" },
  model: { title: "Change model", placeholder: "Choose a model" },
  theme: { title: "Change theme", placeholder: "Choose a theme" },
}

type Action = {
  id: string
  name: string
  icon: LucideIcon
  also?: string // other words to find it by
  shortcut?: Shortcut
  checked?: boolean
  disabled?: boolean
  run: () => void
}

// The composer has the file input. Opening it has to come straight from a key or a click.
const pickFiles = () => document.querySelector<HTMLInputElement>("input[type=file]")?.click()

// QuickActions is the box behind ⌘K. The other shortcuts open it on one of its pages, or skip it.
export function QuickActions(props: {
  chat: ReturnType<typeof useChat>
  page: Page | null // null: closed
  onPage: (page: Page | null) => void
  onSummary: () => void
  onSettings?: () => void
}) {
  const { chat, page, onPage, onSummary, onSettings } = props

  React.useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.repeat) return
      if (matches(e, "actions")) onPage(page === null ? "actions" : null)
      else if (matches(e, "chats")) onPage("chats")
      else if (matches(e, "model")) onPage("model")
      else if (matches(e, "theme")) onPage("theme")
      else if (matches(e, "attach")) {
        pickFiles()
        onPage(null)
      } else if (matches(e, "newChat")) {
        chat.newChat()
        onPage(null)
      } else return
      e.preventDefault()
    }
    addEventListener("keydown", onKey)
    return () => removeEventListener("keydown", onKey)
  })

  return (
    <Dialog.Root open={page !== null} onOpenChange={(open) => !open && onPage(null)}>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-50 bg-black/25 transition-opacity duration-150 data-ending-style:opacity-0 data-starting-style:opacity-0" />
        <Dialog.Popup
          // Whatever was chosen, writing is what comes next.
          finalFocus={() => document.querySelector<HTMLElement>("textarea[aria-label=Message]")}
          className="fixed top-[14dvh] left-1/2 z-50 flex max-h-[min(28rem,72dvh)] w-[calc(100%-2rem)] max-w-xl -translate-x-1/2 flex-col overflow-hidden rounded-2xl bg-popover text-popover-foreground shadow-2xl ring-1 ring-foreground/10 outline-none transition duration-150 data-ending-style:scale-98 data-ending-style:opacity-0 data-starting-style:scale-98 data-starting-style:opacity-0 motion-reduce:transition-none"
        >
          {/* A new key per page: each starts with an empty search. */}
          {page !== null && <ActionList key={page} chat={chat} page={page} onPage={onPage} onSummary={onSummary} onSettings={onSettings} />}
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function ActionList(props: {
  chat: ReturnType<typeof useChat>
  page: Page
  onPage: (page: Page | null) => void
  onSummary: () => void
  onSettings?: () => void
}) {
  const { chat, page, onPage, onSummary, onSettings } = props
  const { toggleSidebar, setOpenMobile } = useSidebar()
  const theme = useTheme()
  const [query, setQuery] = React.useState("")
  const [index, setIndex] = React.useState(0)
  const listId = React.useId()
  const list = React.useRef<HTMLDivElement>(null)
  const input = React.useRef<HTMLInputElement>(null)

  React.useEffect(() => input.current?.focus(), [])

  const done = (run: () => void) => () => {
    run()
    onPage(null)
  }
  const chats: Action[] = (chat.chats ?? []).map((c) => ({
    id: `chat-${c.id}`,
    name: c.title,
    icon: MessageSquareIcon,
    checked: c.id === chat.id,
    run: done(() => {
      if (c.id !== chat.id) void chat.open(c.id)
      setOpenMobile(false)
    }),
  }))
  const actions: Record<Page, Action[]> = {
    actions: [
      {
        id: "new",
        name: "New chat",
        also: "session conversation",
        icon: SquarePenIcon,
        shortcut: "newChat",
        run: done(() => {
          chat.newChat()
          setOpenMobile(false)
        }),
      },
      { id: "chats", name: "Search chats", also: "find sessions conversations history", icon: SearchIcon, shortcut: "chats", run: () => onPage("chats") },
      { id: "attach", name: "Upload files", also: "attach add image pdf document", icon: PaperclipIcon, shortcut: "attach", run: done(pickFiles) },
      { id: "model", name: "Change model", also: chat.models.map((m) => m.name).join(" "), icon: CpuIcon, shortcut: "model", run: () => onPage("model") },
      { id: "summary", name: "Session summary", also: "tokens usage total cost context", icon: ChartNoAxesColumnIcon, disabled: chat.id === null, run: done(onSummary) },
      { id: "theme", name: "Change theme", also: "dark light system appearance", icon: SunMoonIcon, shortcut: "theme", run: () => onPage("theme") },
      { id: "sidebar", name: "Toggle sidebar", also: "show hide", icon: PanelLeftIcon, shortcut: "sidebar", run: done(toggleSidebar) },
      ...(onSettings
        ? [{ id: "settings", name: "Settings", also: "keys models tools mcp vendors", icon: SettingsIcon, run: done(onSettings) }]
        : []),
      ...(query.trim() ? chats : []),
    ],
    chats,
    model: chat.models.map((m) => ({
      id: `model-${m.id}`,
      name: m.group ? `${m.name} (${m.group})` : m.name,
      icon: CpuIcon,
      checked: m.id === chat.model,
      disabled: chat.running || chat.changingModel,
      run: done(() => void chat.changeModel(m.id)),
    })),
    theme: themes.map((t) => ({ ...t, id: `theme-${t.id}`, checked: t.id === theme, run: done(() => setTheme(t.id)) })),
  }

  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  const found = actions[page]
    .filter((a) => {
      const text = `${a.name} ${a.also ?? ""}`.toLowerCase()
      return words.every((w) => text.includes(w))
    })
    .slice(0, 100) // more than anyone reads; typing finds the rest
  const active = Math.min(index, found.length - 1)

  React.useEffect(() => {
    list.current?.querySelector("[aria-selected=true]")?.scrollIntoView({ block: "nearest" })
  }, [active, query])

  function onKeyDown(e: React.KeyboardEvent) {
    if (e.nativeEvent.isComposing) return
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault()
      const step = e.key === "ArrowDown" ? 1 : -1
      if (found.length > 0) setIndex((active + step + found.length) % found.length)
    } else if (e.key === "Enter") {
      e.preventDefault()
      const action = found[active]
      if (action && !action.disabled) action.run()
    } else if (e.key === "Backspace" && query === "" && page !== "actions") {
      e.preventDefault()
      onPage("actions")
    }
  }

  let nothing = ""
  if (page === "chats" && chat.chats === null) nothing = "Loading chats"
  else if (page === "chats" && chat.chats?.length === 0) nothing = "Chats you start are saved here."
  else if (found.length === 0) nothing = query.trim() ? `Nothing matches “${query.trim()}”.` : "Nothing to choose from yet."

  return (
    <>
      <Dialog.Title className="sr-only">{pages[page].title}</Dialog.Title>
      <div className="flex items-center gap-1 border-b px-2">
        {page === "actions" ? (
          <SearchIcon className="mx-2 size-4 shrink-0 text-muted-foreground" />
        ) : (
          <Button variant="ghost" size="icon-sm" aria-label="Back to quick actions" onClick={() => onPage("actions")}>
            <ArrowLeftIcon />
          </Button>
        )}
        <input
          ref={input}
          role="combobox"
          aria-label={pages[page].title}
          aria-expanded="true"
          aria-controls={listId}
          aria-activedescendant={found[active] ? `${listId}-${active}` : undefined}
          autoComplete="off"
          spellCheck={false}
          placeholder={pages[page].placeholder}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value)
            setIndex(0)
          }}
          onKeyDown={onKeyDown}
          className="h-13 min-w-0 flex-1 bg-transparent px-1 text-base outline-none placeholder:text-muted-foreground"
        />
      </div>
      {page === "model" && chat.running && (
        <p className="px-4 pt-3 text-sm text-muted-foreground">You can change the model when the reply is done.</p>
      )}
      <div ref={list} id={listId} role="listbox" aria-label={pages[page].title} className="min-h-0 overflow-y-auto p-2 empty:hidden">
        {found.map((a, i) => (
          <div
            key={a.id}
            id={`${listId}-${i}`}
            role="option"
            aria-selected={i === active}
            aria-disabled={a.disabled}
            onMouseMove={() => i !== active && setIndex(i)}
            onMouseDown={(e) => e.preventDefault()} // the search keeps the focus
            onClick={() => !a.disabled && a.run()}
            className={cn(
              "flex h-10 cursor-pointer items-center gap-3 rounded-lg px-3 text-sm aria-disabled:cursor-default aria-disabled:opacity-50 aria-selected:bg-accent aria-selected:text-accent-foreground",
              "[&>svg]:size-4 [&>svg]:shrink-0 [&>svg]:text-muted-foreground"
            )}
          >
            <a.icon />
            <span className="min-w-0 flex-1 truncate">{a.name}</span>
            {a.checked && <CheckIcon className="text-primary!" aria-label="Current" />}
            {a.shortcut && <kbd className="font-sans text-xs text-muted-foreground max-md:hidden">{shortcutLabel(a.shortcut)}</kbd>}
          </div>
        ))}
      </div>
      {nothing && (
        <p role="status" className="px-4 py-6 text-center text-sm wrap-anywhere text-muted-foreground">
          {nothing}
        </p>
      )}
    </>
  )
}
