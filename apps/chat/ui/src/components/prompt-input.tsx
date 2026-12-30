import * as React from "react"
import { ArrowUpIcon, ChevronDownIcon, PaperclipIcon, SquareIcon } from "lucide-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupTextarea,
} from "@/components/ui/input-group"
import { Attachments } from "@/components/attachments"
import { ContextMeter } from "@/components/context-meter"
import type { Model } from "@/lib/api"
import { readFile, type Attachment } from "@/lib/files"
import { shortcutLabel } from "@/lib/shortcuts"
import { cn } from "cn"

export function PromptInput(props: {
  models: Model[]
  model: string
  running: boolean
  sending: boolean
  changingModel: boolean
  contextUsed: number | null
  contextWindow: number
  onModel: (id: string) => void
  onSend: (text: string, files: Attachment[]) => Promise<boolean>
  onStop: () => void
}) {
  const [text, setText] = React.useState("")
  const input = React.useRef<HTMLTextAreaElement>(null)
  const picker = React.useRef<HTMLInputElement>(null)
  const [files, setFiles] = React.useState<Attachment[]>([])
  const [reading, setReading] = React.useState(0) // files still being read
  const [problem, setProblem] = React.useState("")
  const [dragging, setDragging] = React.useState(false)
  const written = text.trim() !== "" || files.length > 0
  const canSend = written && reading === 0 && !props.sending && !props.changingModel && props.model !== ""

  React.useEffect(() => input.current?.focus(), [])

  async function attach(picked: File[]) {
    setProblem("")
    setReading((n) => n + picked.length)
    for (const file of picked) {
      try {
        const read = await readFile(file)
        setFiles((all) => [...all, read])
      } catch (e) {
        setProblem(e instanceof Error ? e.message : String(e))
      } finally {
        setReading((n) => n - 1)
      }
    }
    input.current?.focus()
  }

  // Files can be dropped anywhere: next to the field, the browser would leave the page to open them.
  React.useEffect(() => {
    const over = (e: DragEvent) => {
      if (!e.dataTransfer?.types.includes("Files")) return
      e.preventDefault()
      setDragging(true)
    }
    const leave = (e: DragEvent) => e.relatedTarget === null && setDragging(false)
    const drop = (e: DragEvent) => {
      setDragging(false)
      if (!e.dataTransfer?.types.includes("Files")) return
      e.preventDefault()
      void attach([...e.dataTransfer.files])
    }
    addEventListener("dragover", over)
    addEventListener("dragleave", leave)
    addEventListener("drop", drop)
    return () => {
      removeEventListener("dragover", over)
      removeEventListener("dragleave", leave)
      removeEventListener("drop", drop)
    }
  }, [])

  async function submit(event: React.FormEvent) {
    event.preventDefault()
    if (!canSend) return
    setText("")
    setFiles([])
    setProblem("")
    // Not sent: put it back, unless something new was typed or attached meanwhile.
    if (!(await props.onSend(text.trim(), files))) {
      setText((now) => now || text)
      setFiles((now) => (now.length > 0 ? now : files))
    }
  }

  return (
    <form onSubmit={submit}>
      {problem && (
        <p role="alert" className="pb-3 text-sm wrap-anywhere text-destructive">
          {problem}
        </p>
      )}
      <input
        ref={picker}
        type="file"
        multiple
        hidden
        onChange={(e) => {
          void attach([...(e.target.files ?? [])])
          e.target.value = "" // so the same file can be picked again
        }}
      />
      <InputGroup className={cn("rounded-2xl [--ring:color-mix(in_oklab,var(--primary)_50%,transparent)] bg-card shadow-[0_2px_4px_-2px_rgb(8_36_48/0.12),0_12px_32px_-12px_rgb(8_36_48/0.22)] dark:bg-card", dragging && "border-ring ring-3 ring-ring/50")}>
        {files.length > 0 && (
          <InputGroupAddon align="block-start" className="px-3 pt-3">
            <Attachments files={files} onRemove={(i) => setFiles((all) => all.filter((_, at) => at !== i))} />
          </InputGroupAddon>
        )}
        <InputGroupTextarea
          ref={input}
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={props.running ? "Add a message for the model's next step" : "Write a message"}
          aria-label="Message"
          className="max-h-60 min-h-16 px-4 pt-3.5 text-base md:text-[0.9375rem]"
          onPaste={(e) => {
            // Text copied from an office app comes with a picture of itself: take the text.
            if (e.clipboardData.files.length === 0 || e.clipboardData.types.includes("text/plain")) return
            e.preventDefault()
            void attach([...e.clipboardData.files])
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault()
              e.currentTarget.form?.requestSubmit()
            }
          }}
        />
        <InputGroupAddon
          align="block-end"
          className="gap-1 px-2 pt-1"
          onClick={(e) => {
            // The whole box is the message field, except for its buttons.
            if (!(e.target as HTMLElement).closest("button")) input.current?.focus()
          }}
        >
          <InputGroupButton
            size="icon-sm"
            aria-label="Attach files"
            title={`Attach files (${shortcutLabel("attach")})`}
            onClick={() => picker.current?.click()}
          >
            <PaperclipIcon />
          </InputGroupButton>
          <DropdownMenu>
            <DropdownMenuTrigger
              // Not disabled while a reply runs: a disabled control greys out the whole input.
              render={<InputGroupButton type="button" size="sm" aria-label="Model" />}
            >
              {props.models.find((m) => m.id === props.model)?.name ?? "Model"}
              <ChevronDownIcon />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" side="top" className="w-56">
              <DropdownMenuGroup>
                <DropdownMenuLabel>
                  {props.running ? "Change it when the reply is done" : "Model for the next message"}
                </DropdownMenuLabel>
                <DropdownMenuRadioGroup value={props.model} onValueChange={props.onModel}>
                  {props.models.map((m, i) => (
                    <React.Fragment key={m.id}>
                      {m.group && m.group !== props.models[i - 1]?.group && <DropdownMenuLabel>{m.group}</DropdownMenuLabel>}
                      <DropdownMenuRadioItem value={m.id} closeOnClick disabled={props.running}>
                        {m.name}
                      </DropdownMenuRadioItem>
                    </React.Fragment>
                  ))}
                </DropdownMenuRadioGroup>
              </DropdownMenuGroup>
            </DropdownMenuContent>
          </DropdownMenu>
          <span className="ml-auto" />
          {props.contextUsed !== null && props.contextWindow > 0 && (
            <ContextMeter used={props.contextUsed} size={props.contextWindow} />
          )}
          {props.running && (
            <InputGroupButton
              type="button"
              variant={written ? "outline" : "default"}
              size="icon-sm"
              className="rounded-xl"
              aria-label="Stop"
              onClick={props.onStop}
            >
              <SquareIcon className="fill-current" />
            </InputGroupButton>
          )}
          {(!props.running || written) && (
            <InputGroupButton
              type="submit"
              variant="default"
              size="icon-sm"
              className="rounded-xl transition-opacity aria-disabled:opacity-40"
              aria-label="Send"
              aria-disabled={!canSend}
            >
              <ArrowUpIcon />
            </InputGroupButton>
          )}
        </InputGroupAddon>
      </InputGroup>
    </form>
  )
}
