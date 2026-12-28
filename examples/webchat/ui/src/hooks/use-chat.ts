import * as React from "react"

import { api, type ChatRow, type Message, type Model, type Part } from "@/lib/api"

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))
const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

// useChat holds the conversation on screen and the list of saved ones.
export function useChat() {
  const [models, setModels] = React.useState<Model[]>([])
  const [chats, setChats] = React.useState<ChatRow[]>([])
  const [model, setModel] = React.useState("")
  const [id, setId] = React.useState<string | null>(null) // null: not started yet
  const [messages, setMessages] = React.useState<Message[]>([])
  const [live, setLive] = React.useState<Part[]>([]) // the message being written
  const [running, setRunning] = React.useState(false)
  const [changingModel, setChangingModel] = React.useState(false)
  const [notice, setNotice] = React.useState("")

  // Goes up whenever another conversation is shown. Work started for an earlier one compares it
  // and leaves the screen alone.
  const [view, setView] = React.useState(0)
  const latest = React.useRef(0)
  const nextView = () => {
    setView(++latest.current)
    return latest.current
  }

  const show = (next: string | null) => {
    setId(next)
    history.replaceState(null, "", next ? "#" + next : location.pathname)
  }

  const refreshList = () => api.chats().then(setChats, () => {})

  function newChat() {
    nextView()
    show(null)
    setMessages([])
    setLive([])
    setRunning(false)
    setNotice("")
  }

  async function open(next: string) {
    const mine = nextView()
    let waited = false
    setNotice("")
    setLive([])
    try {
      for (;;) {
        const chat = await api.get(next)
        if (mine !== latest.current) return
        show(chat.id)
        setModel(chat.model)
        setMessages(chat.messages)
        setRunning(chat.running)
        if (!chat.running) break
        // The reply was started by an earlier visit: there is no stream to join, so ask again.
        waited = true
        await sleep(700)
        if (mine !== latest.current) return
      }
      if (waited) void refreshList()
    } catch (e) {
      if (mine !== latest.current) return
      setRunning(false)
      setNotice(errorText(e))
    }
  }

  // send returns false when the message never reached the server, so the text can be kept.
  async function send(text: string) {
    const mine = latest.current
    const current = () => mine === latest.current
    let sent = false
    let finished = false
    setRunning(true)
    setNotice("")
    try {
      let to = id
      if (to === null) {
        const chat = await api.create(model)
        if (!current()) return true
        show(chat.id)
        setMessages(chat.messages)
        to = chat.id
      }
      const read = await api.send(to, text)
      sent = true
      await read((u) => {
        if (u.type === "done") {
          finished = true
          void refreshList()
        }
        if (!current()) return
        switch (u.type) {
          case "text":
          case "thinking": {
            const type = u.type === "text" ? "text" : "reasoning"
            setLive((parts) => {
              const last = parts.at(-1)
              return last?.type === type
                ? [...parts.slice(0, -1), { type, text: last.text + u.text }]
                : [...parts, { type, text: u.text }]
            })
            break
          }
          case "message": // the finished message replaces what was streamed
            setLive([])
            setMessages((all) => [...all, u.message])
            break
          case "error":
            setNotice(u.text)
            break
          case "done":
            setRunning(false)
        }
      })
      if (!finished) {
        throw new Error("The connection dropped. Reopen the conversation to see the full reply.")
      }
    } catch (e) {
      if (!current()) return true
      setLive([])
      setRunning(false)
      setNotice(errorText(e))
    }
    return sent
  }

  function stop() {
    if (id) api.stop(id).catch((e) => setNotice(errorText(e)))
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
    api.models().then(
      (all) => {
        setModels(all)
        setModel((m) => m || all[0].id)
      },
      (e) => setNotice(errorText(e))
    )
    const saved = decodeURIComponent(location.hash.slice(1))
    if (saved) void open(saved)
    void refreshList()
    // Only on load.
  }, [])

  return {
    models, chats, model, id, messages, live, running, changingModel, notice, view,
    newChat, open, send, stop, changeModel,
  }
}
