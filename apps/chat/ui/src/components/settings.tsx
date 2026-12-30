import * as React from "react"
import { Dialog } from "@base-ui/react/dialog"
import { ChevronRightIcon, CpuIcon, PlugIcon, SlidersHorizontalIcon, Trash2Icon, XIcon } from "lucide-react"
import { cn } from "cn"

import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import { settings, type Choice, type Connection, type Server, type Settings as All, type Vendor } from "@/lib/settings"

const tabs = [
  { id: "models", name: "Models", icon: CpuIcon },
  { id: "tools", name: "Tools", icon: PlugIcon },
  { id: "general", name: "General", icon: SlidersHorizontalIcon },
] as const

// run does a change and shows the settings that come back. It returns false when it failed.
type Run = (change: Promise<All>) => Promise<boolean>

export function Settings({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog.Root open={open} onOpenChange={(open) => !open && onClose()}>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-50 bg-black/25 transition-opacity duration-150 data-ending-style:opacity-0 data-starting-style:opacity-0" />
        <Dialog.Popup className="fixed top-1/2 left-1/2 z-50 flex h-[min(42rem,90dvh)] w-[calc(100%-2rem)] max-w-3xl -translate-1/2 flex-col overflow-hidden rounded-2xl bg-popover text-sm text-popover-foreground shadow-2xl ring-1 ring-foreground/10 transition-opacity duration-150 outline-none data-ending-style:opacity-0 data-starting-style:opacity-0 sm:flex-row">
          <Content />
          <Dialog.Close render={<Button variant="ghost" size="icon-sm" className="absolute top-3 right-3" />}>
            <XIcon />
            <span className="sr-only">Close</span>
          </Dialog.Close>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function Content() {
  const [all, setAll] = React.useState<All | null>(null)
  const [tab, setTab] = React.useState<(typeof tabs)[number]["id"]>("models")
  const [problem, setProblem] = React.useState("")
  const failed = (e: unknown) => setProblem(e instanceof Error ? e.message : String(e))

  React.useEffect(() => void settings.get().then(setAll, failed), [])
  const connecting = all?.servers.some((s) => s.state === "connecting")
  React.useEffect(() => {
    if (!connecting) return
    const timer = setInterval(() => settings.get().then(setAll, failed), 700)
    return () => clearInterval(timer)
  }, [connecting])

  const run: Run = async (change) => {
    setProblem("")
    try {
      setAll(await change)
      return true
    } catch (e) {
      failed(e)
      return false
    }
  }

  return (
    <>
      <nav className="flex shrink-0 gap-1 border-b bg-sidebar p-3 max-sm:pr-12 sm:w-44 sm:flex-col sm:border-r sm:border-b-0">
        <Dialog.Title className="px-2 pt-1 pb-2 text-base font-semibold max-sm:sr-only">Settings</Dialog.Title>
        {tabs.map((t) => (
          <Button
            key={t.id}
            variant="ghost"
            aria-current={t.id === tab || undefined}
            className={cn("justify-start font-normal", t.id === tab && "bg-sidebar-accent font-medium")}
            onClick={() => {
              setTab(t.id)
              setProblem("")
            }}
          >
            <t.icon />
            {t.name}
          </Button>
        ))}
      </nav>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        <div className="min-h-0 flex-1 overflow-y-auto p-5 pt-12">
          {all && tab === "models" && <Models all={all} run={run} />}
          {all && tab === "tools" && <Tools all={all} run={run} />}
          {all && tab === "general" && <General all={all} run={run} />}
        </div>
        {problem && (
          <p role="alert" className="border-t px-5 py-3 wrap-anywhere text-destructive">
            {problem}
          </p>
        )}
      </div>
    </>
  )
}

function Heading({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="pb-4">
      <h3 className="text-base font-semibold">{title}</h3>
      <p className="text-muted-foreground text-pretty">{children}</p>
    </div>
  )
}

const selectStyle =
  "h-8 min-w-0 rounded-lg border border-input bg-background px-2 text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50"

function Models({ all, run }: { all: All; run: Run }) {
  const [open, setOpen] = React.useState("")
  const [vendor, setVendor] = React.useState(all.vendors[0].id)
  const add = async () => {
    const before = new Set(all.connections.map((c) => c.id))
    await run(
      settings.addConnection(vendor).then((next) => {
        setOpen(next.connections.find((c) => !before.has(c.id))?.id ?? "")
        return next
      })
    )
  }
  return (
    <>
      <Heading title="Models">
        Connect the vendors you have a key for, or a server on this computer, then pick the models to use.{" "}
        {all.keys === "keychain"
          ? "Keys are kept in this computer's keychain."
          : "This computer has no keychain the app can use, so keys are kept in a file that only you can read."}
      </Heading>
      <div className="flex flex-col gap-2">
        {all.connections.map((c) => (
          <ConnectionCard
            key={c.id}
            connection={c}
            vendor={all.vendors.find((v) => v.id === c.vendor)!}
            open={open === c.id}
            onOpen={() => setOpen(open === c.id ? "" : c.id)}
            run={run}
          />
        ))}
      </div>
      <form
        className="flex gap-2 pt-4"
        onSubmit={(e) => {
          e.preventDefault()
          void add()
        }}
      >
        <select aria-label="Vendor" className={cn(selectStyle, "flex-1")} value={vendor} onChange={(e) => setVendor(e.target.value)}>
          {all.vendors.map((v) => (
            <option key={v.id} value={v.id}>
              {v.name}
            </option>
          ))}
        </select>
        <Button type="submit">Add</Button>
      </form>
    </>
  )
}

function ConnectionCard(props: { connection: Connection; vendor: Vendor; open: boolean; onOpen: () => void; run: Run }) {
  const { connection: c, vendor, open, onOpen, run } = props
  const [edited, setEdited] = React.useState<Record<string, string>>({})
  const [name, setName] = React.useState(c.name)
  const [offered, setOffered] = React.useState<Choice[] | null>(null)
  const [loading, setLoading] = React.useState(false)
  const [problem, setProblem] = React.useState("")
  const complete = vendor.fields.every((f) => f.optional || c.values[f.id] || c.saved[f.id])

  const load = async () => {
    setLoading(true)
    setProblem("")
    try {
      setOffered(await settings.offered(c.id))
    } catch (e) {
      setProblem(e instanceof Error ? e.message : String(e))
    }
    setLoading(false)
  }
  const pick = (models: Choice[]) => run(settings.changeConnection(c.id, { models }))
  const count = c.models.length === 1 ? "1 model" : `${c.models.length} models`

  return (
    <section className="rounded-xl border">
      <button
        type="button"
        aria-expanded={open}
        onClick={onOpen}
        className="flex w-full cursor-pointer items-center gap-2 rounded-xl px-3 py-2.5 text-left outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
      >
        <ChevronRightIcon className={cn("size-4 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")} />
        <span className="min-w-0 flex-1 truncate font-medium">{c.name}</span>
        <span className="text-muted-foreground">{complete ? count : "Not set up yet"}</span>
      </button>
      {open && (
        <div className="flex flex-col gap-4 border-t p-3">
          <form
            className="flex flex-col gap-3"
            onSubmit={async (e) => {
              e.preventDefault()
              if (!(await run(settings.changeConnection(c.id, { name: name.trim() || vendor.name, values: edited })))) return
              setEdited({})
              if (vendor.lists) void load()
            }}
          >
            <LabeledInput label="Name" value={name} onChange={setName} />
            {vendor.fields.map((f) => (
              <LabeledInput
                key={f.id}
                label={f.optional ? `${f.label} (optional)` : f.label}
                hint={f.hint}
                secret={f.secret}
                placeholder={f.secret && c.saved[f.id] ? "Saved. Type to replace it." : undefined}
                value={edited[f.id] ?? c.values[f.id] ?? ""}
                onChange={(v) => setEdited({ ...edited, [f.id]: v })}
              />
            ))}
            <div className="flex gap-2">
              <Button type="submit">Save</Button>
              {vendor.fields.some((f) => f.secret && c.saved[f.id]) && (
                <Button
                  type="button"
                  variant="outline"
                  onClick={() =>
                    run(
                      settings.changeConnection(c.id, {
                        values: Object.fromEntries(vendor.fields.filter((f) => f.secret).map((f) => [f.id, ""])),
                      })
                    )
                  }
                >
                  Remove key
                </Button>
              )}
              <Button type="button" variant="ghost" className="ml-auto text-destructive" onClick={() => run(settings.removeConnection(c.id))}>
                <Trash2Icon />
                Remove connection
              </Button>
            </div>
          </form>
          {complete && (
            <ModelPicker
              picked={c.models}
              offered={offered}
              lists={vendor.lists}
              loading={loading}
              problem={problem}
              onLoad={load}
              onPick={pick}
            />
          )}
        </div>
      )}
    </section>
  )
}

function ModelPicker(props: {
  picked: Choice[]
  offered: Choice[] | null
  lists: boolean
  loading: boolean
  problem: string
  onLoad: () => void
  onPick: (models: Choice[]) => Promise<boolean>
}) {
  const { picked, offered, onPick } = props
  const [query, setQuery] = React.useState("")
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  const rest = (offered ?? []).filter((m) => !picked.some((p) => p.id === m.id))
  const found = [...picked, ...rest].filter((m) => words.every((w) => `${m.name} ${m.id}`.toLowerCase().includes(w)))
  const typed = query.trim()
  const known = [...picked, ...rest].some((m) => m.id === typed)
  const shown = found.slice(0, 100)
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-2">
        <h4 className="flex-1 font-medium">Models</h4>
        {props.lists && (
          <Button variant="outline" size="sm" disabled={props.loading} onClick={props.onLoad}>
            {props.loading && <Spinner />}
            {offered ? "Load the list again" : "Show what is offered"}
          </Button>
        )}
      </div>
      {props.problem && (
        <p role="alert" className="wrap-anywhere text-destructive">
          {props.problem}
        </p>
      )}
      <Input
        aria-label="Search models, or type a model ID"
        placeholder={props.lists ? "Search, or type a model ID" : "Type a model ID"}
        autoComplete="off"
        spellCheck={false}
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        onKeyDown={async (e) => {
          if (e.key !== "Enter" || !typed || known) return
          e.preventDefault()
          if (await onPick([...picked, { id: typed, name: typed }])) setQuery("")
        }}
      />
      {typed && !known && (
        <Button
          variant="outline"
          className="justify-start font-normal"
          onClick={async () => {
            if (await onPick([...picked, { id: typed, name: typed }])) setQuery("")
          }}
        >
          Add “<span className="truncate">{typed}</span>” by its ID
        </Button>
      )}
      <ul className="max-h-72 overflow-y-auto">
        {shown.map((m) => {
          const on = picked.some((p) => p.id === m.id)
          return (
            <li key={m.id}>
              <label className="flex cursor-pointer items-center gap-2 rounded-lg px-2 py-1.5 hover:bg-muted">
                <input
                  type="checkbox"
                  className="size-4 accent-primary"
                  checked={on}
                  onChange={() => onPick(on ? picked.filter((p) => p.id !== m.id) : [...picked, m])}
                />
                <span className="min-w-0 truncate" title={m.id}>
                  {m.name}
                </span>
                {m.noTools && <span className="ml-auto shrink-0 text-xs text-muted-foreground">Can't use tools</span>}
              </label>
            </li>
          )
        })}
      </ul>
      {found.length > shown.length && (
        <p className="text-muted-foreground">{found.length - shown.length} more. Search to find them.</p>
      )}
      {found.length === 0 && !typed && <p className="text-muted-foreground">No models picked yet.</p>}
    </div>
  )
}

function LabeledInput(props: {
  label: string
  hint?: string
  secret?: boolean
  placeholder?: string
  value: string
  onChange: (value: string) => void
}) {
  const id = React.useId()
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id}>{props.label}</label>
      <Input
        id={id}
        type={props.secret ? "password" : "text"}
        autoComplete="off"
        spellCheck={false}
        aria-describedby={props.hint ? id + "hint" : undefined}
        placeholder={props.placeholder}
        value={props.value}
        onChange={(e) => props.onChange(e.target.value)}
      />
      {props.hint && (
        <span id={id + "hint"} className="text-xs text-muted-foreground">
          {props.hint}
        </span>
      )}
    </div>
  )
}

function Tools({ all, run }: { all: All; run: Run }) {
  const [adding, setAdding] = React.useState(false)
  return (
    <>
      <Heading title="Tools">
        MCP servers give models tools, such as your files, a calendar or a database. You are asked before a tool runs,
        until you allow it for good.
      </Heading>
      <div className="flex flex-col gap-2">
        {all.servers.map((s) => (
          <ServerCard key={s.id} server={s} run={run} />
        ))}
        {adding ? (
          <ServerForm
            onCancel={() => setAdding(false)}
            onSave={async (server) => {
              if (await run(settings.addServer(server))) setAdding(false)
            }}
          />
        ) : (
          <Button variant="outline" className="self-start" onClick={() => setAdding(true)}>
            Add an MCP server
          </Button>
        )}
      </div>

      <label className="mt-6 flex cursor-pointer items-start gap-3 border-t pt-5">
        <input
          type="checkbox"
          className="mt-0.5 size-4 accent-primary"
          checked={all.shell}
          onChange={(e) => run(settings.change({ shell: e.target.checked }))}
        />
        <span>
          <span className="font-medium">Let models run commands on this computer</span>
          <span className="block text-muted-foreground">
            They run as you and can read, change and delete your files. You see each command first and have to allow it.
          </span>
        </span>
      </label>

      {all.allowed.length > 0 && (
        <div className="mt-6 border-t pt-5">
          <h4 className="pb-2 font-medium">Tools that run without asking</h4>
          <ul>
            {all.allowed.map((tool) => (
              <li key={tool} className="flex items-center gap-2 py-1">
                <span className="min-w-0 flex-1 truncate font-mono text-xs">{tool}</span>
                <Button variant="outline" size="sm" onClick={() => run(settings.askAgain(tool))}>
                  Ask again
                </Button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </>
  )
}

const states = { off: "Off", connecting: "Connecting", ready: "", failed: "Not connected" }

function ServerCard({ server: s, run }: { server: Server; run: Run }) {
  const tools = s.tools.length === 1 ? "1 tool" : `${s.tools.length} tools`
  return (
    <section className="flex flex-col gap-2 rounded-xl border p-3">
      <div className="flex items-center gap-2">
        <span className="font-medium">{s.name.replaceAll("_", " ")}</span>
        <span className="flex flex-1 items-center gap-1.5 text-muted-foreground">
          {s.state === "connecting" && <Spinner />}
          {states[s.state] || tools}
        </span>
        {s.state !== "off" && s.state !== "connecting" && (
          <Button variant="ghost" size="sm" onClick={() => run(settings.changeServer(s.id, {}))}>
            Connect again
          </Button>
        )}
        <Button variant="ghost" size="sm" onClick={() => run(settings.changeServer(s.id, { off: !s.off }))}>
          {s.off ? "Turn on" : "Turn off"}
        </Button>
        <Button variant="ghost" size="icon-sm" aria-label={`Remove ${s.name}`} onClick={() => run(settings.removeServer(s.id))}>
          <Trash2Icon />
        </Button>
      </div>
      <p className="truncate font-mono text-xs text-muted-foreground" title={s.url || s.command}>
        {s.url || s.command}
      </p>
      {s.error && <p className="max-h-32 overflow-y-auto text-xs whitespace-pre-wrap wrap-anywhere text-destructive">{s.error}</p>}
      {s.tools.length > 0 && (
        <p className="line-clamp-2 text-xs text-muted-foreground">
          {s.tools.map((t) => t.slice(s.name.length + 2).replaceAll("_", " ")).join(", ")}
        </p>
      )}
    </section>
  )
}

function ServerForm(props: {
  onSave: (server: { name: string; command?: string; url?: string; secret?: string }) => void
  onCancel: () => void
}) {
  const [remote, setRemote] = React.useState(false)
  const [name, setName] = React.useState("")
  const [where, setWhere] = React.useState("")
  const [secret, setSecret] = React.useState("")
  return (
    <form
      className="flex flex-col gap-3 rounded-xl border p-3"
      onSubmit={(e) => {
        e.preventDefault()
        props.onSave({ name, [remote ? "url" : "command"]: where, secret: secret || undefined })
      }}
    >
      <label className="flex flex-col gap-1">
        <span>Kind</span>
        <select className={selectStyle} value={remote ? "url" : "command"} onChange={(e) => setRemote(e.target.value === "url")}>
          <option value="command">A program on this computer</option>
          <option value="url">A web address</option>
        </select>
      </label>
      <LabeledInput label="Name" placeholder="files" value={name} onChange={setName} />
      <LabeledInput
        label={remote ? "Address" : "Command"}
        placeholder={remote ? "https://example.com/mcp" : "npx -y @modelcontextprotocol/server-filesystem ~/Documents"}
        hint={remote ? undefined : "The app starts it with your rights, so only add programs you trust."}
        value={where}
        onChange={setWhere}
      />
      <label className="flex flex-col gap-1">
        <span>{remote ? "Headers (optional)" : "Environment variables (optional)"}</span>
        <Textarea
          rows={2}
          spellCheck={false}
          className="font-mono text-xs"
          placeholder={remote ? "Authorization: Bearer ..." : "API_TOKEN=..."}
          value={secret}
          onChange={(e) => setSecret(e.target.value)}
        />
        <span className="text-xs text-muted-foreground">One per line. Kept with your keys.</span>
      </label>
      <div className="flex gap-2">
        <Button type="submit">Add</Button>
        <Button type="button" variant="ghost" onClick={props.onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  )
}

function General({ all, run }: { all: All; run: Run }) {
  const [text, setText] = React.useState(all.instructions)
  const models = all.connections.flatMap((c) => c.models.map((m) => ({ id: `${c.id}/${m.id}`, name: `${m.name} (${c.name})` })))
  return (
    <div className="flex flex-col gap-5">
      <label className="flex flex-col gap-1">
        <span className="font-medium">Model for new chats</span>
        <select
          className={selectStyle}
          value={models.some((m) => m.id === all.default) ? all.default : ""}
          onChange={(e) => run(settings.change({ default: e.target.value }))}
        >
          <option value="">The first one</option>
          {models.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name}
            </option>
          ))}
        </select>
      </label>
      <label className="flex flex-col gap-1">
        <span className="font-medium">Reasoning</span>
        <select className={selectStyle} value={all.reasoning} onChange={(e) => run(settings.change({ reasoning: e.target.value }))}>
          <option value="">As the model likes</option>
          <option value="low">Low</option>
          <option value="medium">Medium</option>
          <option value="high">High</option>
        </select>
        <span className="text-xs text-muted-foreground">
          How long models think before they answer. Models that can't be told may answer with an error. Local models are
          not told.
        </span>
      </label>
      <form
        className="flex flex-col gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          void run(settings.change({ instructions: text }))
        }}
      >
        <label className="flex flex-col gap-1">
          <span className="font-medium">Instructions for every chat</span>
          <Textarea rows={5} placeholder="Answer in short sentences." value={text} onChange={(e) => setText(e.target.value)} />
        </label>
        <Button type="submit" className="self-start" disabled={text === all.instructions}>
          Save instructions
        </Button>
      </form>
    </div>
  )
}
