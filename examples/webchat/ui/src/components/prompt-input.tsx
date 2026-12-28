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
import type { Model } from "@/lib/api"

export function PromptInput(props: {
  models: Model[]
  model: string
  running: boolean
  changingModel: boolean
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
      <InputGroup>
        <InputGroupTextarea
          ref={input}
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder="Message"
          aria-label="Message"
          className="max-h-60 min-h-14"
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault()
              e.currentTarget.form?.requestSubmit()
            }
          }}
        />
        <InputGroupAddon align="block-end" className="pt-1">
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
          {props.running ? (
            <InputGroupButton
              type="button"
              variant="default"
              size="icon-sm"
              className="ml-auto"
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
              className="ml-auto aria-disabled:opacity-50"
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
