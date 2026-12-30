import * as React from "react"
import { ArrowUpIcon, ChevronDownIcon, SquareIcon } from "lucide-react"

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
import { ContextMeter } from "@/components/context-meter"
import type { Model } from "@/lib/api"

export function PromptInput(props: {
  models: Model[]
  model: string
  running: boolean
  changingModel: boolean
  contextUsed: number | null
  contextWindow: number
  onModel: (id: string) => void
  onSend: (text: string) => Promise<boolean>
  onStop: () => void
}) {
  const [text, setText] = React.useState("")
  const input = React.useRef<HTMLTextAreaElement>(null)
  const canSend = text.trim() !== "" && !props.running && !props.changingModel && props.model !== ""

  React.useEffect(() => input.current?.focus(), [])

  async function submit(event: React.FormEvent) {
    event.preventDefault()
    if (!canSend) return
    setText("")
    // Not sent: put the text back, unless something new was typed meanwhile.
    if (!(await props.onSend(text.trim()))) setText((now) => now || text)
  }

  return (
    <form onSubmit={submit}>
      <InputGroup className="rounded-2xl [--ring:color-mix(in_oklab,var(--primary)_50%,transparent)] bg-card shadow-[0_2px_4px_-2px_rgb(8_36_48/0.12),0_12px_32px_-12px_rgb(8_36_48/0.22)] dark:bg-card">
        <InputGroupTextarea
          ref={input}
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder="Ask about a city"
          aria-label="Message"
          className="max-h-60 min-h-16 px-4 pt-3.5 text-base md:text-[0.9375rem]"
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
                  {props.models.map((m) => (
                    <DropdownMenuRadioItem key={m.id} value={m.id} closeOnClick disabled={props.running}>
                      {m.name}
                    </DropdownMenuRadioItem>
                  ))}
                </DropdownMenuRadioGroup>
              </DropdownMenuGroup>
            </DropdownMenuContent>
          </DropdownMenu>
          <span className="ml-auto" />
          {props.contextUsed !== null && props.contextWindow > 0 && (
            <ContextMeter used={props.contextUsed} size={props.contextWindow} />
          )}
          {props.running ? (
            <InputGroupButton
              type="button"
              variant="default"
              size="icon-sm"
              className="rounded-xl"
              aria-label="Stop"
              onClick={props.onStop}
            >
              <SquareIcon className="fill-current" />
            </InputGroupButton>
          ) : (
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
