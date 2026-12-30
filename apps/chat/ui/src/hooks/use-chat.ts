import * as React from "react"

import { api, type Ask, type ChatRow, type Message, type Model, type Page, type Part, type Update } from "@/lib/api"
import type { Attachment } from "@/lib/files"

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))
const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

// useChat holds the conversation on screen and the list of saved ones.
export function useChat() {
  const [page, setPage] = React.useState<Page>({ title: "", text: "" })
  const [models, setModels] = React.useState<Model[] | null>(null) // null: loading
  const [chats, setChats] = React.useState<ChatRow[] | null>(null) // null: loading
  const [contextWindow, setContextWindow] = React.useState(0)
  const [model, setModel] = React.useState("")
  const [id, setId] = React.useState<string | null>(null) // null: not started yet
  const [messages, setMessages] = React.useState<Message[]>([])
  const [live, setLive] = React.useState<Part[]>([]) // the message being written
  const [queued, setQueued] = React.useState<Message[]>([]) // sent during the reply, not seen by the model yet
  const [asking, setAsking] = React.useState<Ask[]>([]) // tool calls that wait for a yes
  const [running, setRunning] = React.useState(false)
  const [sending, setSending] = React.useState(false) // a message is on its way to the server
  const [compacting, setCompacting] = React.useState(false)
  const [changingModel, setChangingModel] = React.useState(false)
  const [notice, setNotice] = React.useState("")

  // Goes up whenever another conversation is shown. Work started for an earlier one compares it
  // and leaves the screen alone.
  const [view, setView] = React.useState(0)
  const latest = React.useRef(0)
  const following = React.useRef<AbortController | null>(null)
  const nextView = () => {
    following.current?.abort()
    pending.current = []
    setSending(false)
    setQueued([])
    setAsking([])
    setView(++latest.current)
    return latest.current
  }

  const show = (next: string | null) => {
    setId(next)
    history.replaceState(null, "", next ? "#" + next : location.pathname)
  }

  const refreshModels = () =>
    api.models().then(
      (all) => {
        setModels(all)
        // The page's model may be gone, and the first is the default.
        setModel((m) => (all.some((a) => a.id === m) ? m : (all[0]?.id ?? "")))
      },
      (e) => setNotice(errorText(e))
    )

  const refreshList = () => api.chats().then(setChats, () => setChats((all) => all ?? []))

  function newChat() {
    nextView()
    show(null)
    setMessages([])
    setLive([])
    setRunning(false)
    setNotice("")
  }

  // Text can arrive much faster than the screen shows it: draw once per frame.
  const pending = React.useRef<Part[]>([])
  const addTo = (parts: Part[], type: string, text = "") => {
    const last = parts.at(-1)
    return last?.type === type ? [...parts.slice(0, -1), { type, text: last.text + text }] : [...parts, { type, text }]
  }
  const flush = () => {
    const add = pending.current
    if (add.length === 0) return
    pending.current = []
    setLive((parts) => add.reduce((all, p) => addTo(all, p.type, p.text), parts))
  }

  // apply shows one update of the reply in progress.
  function apply(u: Update) {
    if (u.type !== "text" && u.type !== "thinking") flush()
    switch (u.type) {
      case "snapshot":
        show(u.chat.id)
        setModel(u.chat.model)
        setMessages(u.chat.messages)
        setLive(u.chat.live)
        setQueued(u.chat.queued)
        setAsking(u.chat.asking)
        setCompacting(u.chat.compacting)
        setContextWindow(u.chat.window)
        setRunning(u.chat.running)
        break
      case "text":
      case "thinking": {
        const type = u.type === "text" ? "text" : "reasoning"
        setRunning(true) // the end of the reply before this one can arrive late
        if (pending.current.length === 0) requestAnimationFrame(flush)
        pending.current = addTo(pending.current, type, u.text)
        break
      }
      case "compacting":
        setCompacting(true)
        break
      case "message": // the finished message replaces what was streamed
        setLive([])
        setCompacting(false)
        setMessages((all) => [...all, u.message])
        setQueued((all) => all.filter((m) => m.id !== u.message.id))
        break
      case "queued":
        setQueued((all) => [...all, u.message])
        break
      case "ask":
        setAsking((all) => [...all.filter((a) => a.id !== u.ask.id), u.ask])
        break
      case "answered":
        setAsking((all) => all.filter((a) => a.id !== u.ask.id))
        break
      case "error":
        setCompacting(false)
        setNotice(u.text)
        break
      case "done":
        setAsking([])
        setRunning(false)
    }
  }

  // follow shows a conversation and the reply in progress until it is finished. When the
  // connection drops it joins again; it throws when the server can't be reached.
  async function follow(to: string, mine: number) {
    const abort = new AbortController()
    following.current = abort
    let joined = false
    for (;;) {
      const read = await api.watch(to, abort.signal)
      let finished = false
      await read((u) => {
        if (mine !== latest.current) return
        apply(u)
        if (u.type === "snapshot") {
          joined ||= u.chat.running
          finished = !u.chat.running
        }
        if (u.type === "done") finished = true
      }).catch(() => {}) // dropped
      if (mine !== latest.current) return
      if (finished) {
        if (joined) void refreshList()
        return
      }
      await sleep(700)
      if (mine !== latest.current) return
    }
  }

  async function open(next: string) {
    const mine = nextView()
    setNotice("")
    setLive([])
    try {
      await follow(next, mine)
    } catch (e) {
      if (mine !== latest.current) return
      setRunning(false)
      setNotice(errorText(e))
    }
  }

  // send works during a reply too: the server queues the message for the model's next step. It returns
  // false when the message never reached the server, so it can be kept.
  async function send(text: string, files: Attachment[] = []) {
    const mine = latest.current
    const current = () => mine === latest.current
    let sent = false
    let finished = false
    const joining = running // a reply is in progress, and another call shows it
    setSending(true)
    if (!joining) {
      setRunning(true)
      setCompacting(false)
    }
    setNotice("")
    try {
      let to = id
      if (to === null) {
        const chat = await api.create(model)
        if (!current()) return true
        show(chat.id)
        setMessages(chat.messages)
        setContextWindow(chat.window)
        to = chat.id
      }
      const names: string[] = []
      for (const f of files) names.push(await api.upload(to, f.name, f.blob))
      if (!current()) return true
      const read = await api.send(to, text, names)
      sent = true
      if (current()) setSending(false)
      if (read === null) {
        if (!joining && current()) {
          await follow(to, mine)
          void refreshList()
        }
        return true
      }
      await read((u) => {
        if (u.type === "done") {
          finished = true
          void refreshList()
        }
        if (current()) apply(u)
      }).catch(() => {}) // dropped
      if (!finished && current()) {
        await follow(to, mine)
        void refreshList()
      }
    } catch (e) {
      if (!current()) return true
      setSending(false)
      if (!joining) {
        setLive([])
        setRunning(false)
      }
      setNotice(errorText(e))
    }
    return sent
  }

  function stop() {
    if (id) api.stop(id).catch((e) => setNotice(errorText(e)))
  }

  function answer(ask: Ask, allow: boolean, always = false) {
    if (id) api.answer(id, ask.id, allow, always).catch((e) => setNotice(errorText(e)))
  }

  async function remove(chat: string) {
    try {
      await api.remove(chat)
      if (chat === id) newChat()
    } catch (e) {
      setNotice(errorText(e))
    }
    void refreshList()
  }

  async function changeModel(next: string) {
    if (next === model) return
    if (id === null) {
      setModel(next)
      return
    }
    const mine = latest.current
    setNotice("")
    setChangingModel(true) // the next message must not overtake the change
    try {
      const chat = await api.setModel(id, next)
      if (mine !== latest.current) return
      setModel(chat.model)
      setMessages(chat.messages)
    } catch (e) {
      if (mine === latest.current) setNotice(errorText(e))
    } finally {
      setChangingModel(false)
    }
  }

  React.useEffect(() => {
    // The page says how updates arrive, so it comes before a conversation that may be in progress.
    const loaded = api.page().then(setPage, (e) => setNotice(errorText(e)))
    void refreshModels()
    const saved = decodeURIComponent(location.hash.slice(1))
    if (saved) void loaded.then(() => {
        if (latest.current === 0) return open(saved)
      })
    void refreshList()
    // Only on load.
  }, [])

  return {
    page, models: models ?? [], noModels: models?.length === 0, chats, model, asking, id, messages, live, queued, running, sending, compacting, contextWindow, changingModel, notice, view,
    newChat, open, send, stop, changeModel, answer, remove, refreshModels,
  }
}
