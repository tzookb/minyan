import { ShieldQuestionIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import type { Ask } from "@/lib/api"

// Approval asks whether a tool may run. It shows the arguments in full: they are what the yes is for.
export function Approval({ ask, onAnswer }: { ask: Ask; onAnswer: (allow: boolean, always?: boolean) => void }) {
  const command = ask.tool === "bash" && typeof ask.args.command === "string" ? ask.args.command : null
  // The tools of an MCP server have its name in front: github__create_issue.
  const [server, tool] = ask.tool.includes("__") ? ask.tool.split(/__(.*)/s) : ["", ask.tool]
  return (
    <section
      role="alertdialog"
      aria-label={command ? "Allow a command" : `Allow ${tool}`}
      className="mb-3 flex flex-col gap-3 rounded-2xl border bg-card p-4 text-sm"
    >
      <p className="flex items-center gap-2">
        <ShieldQuestionIcon className="size-4 shrink-0 text-primary" />
        {command ? (
          "Run this command on your computer?"
        ) : (
          <span className="min-w-0 wrap-anywhere">
            Run <span className="font-medium">{tool.replaceAll("_", " ")}</span>
            {server && ` from ${server.replaceAll("_", " ")}`}?
          </span>
        )}
      </p>
      <pre className="max-h-48 overflow-auto rounded-lg bg-muted px-3 py-2 font-mono text-xs whitespace-pre-wrap wrap-anywhere">
        {command ?? JSON.stringify(ask.args, null, 2)}
      </pre>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" onClick={() => onAnswer(true)}>
          Allow once
        </Button>
        {!command && (
          <Button size="sm" variant="outline" onClick={() => onAnswer(true, true)}>
            Always allow this tool
          </Button>
        )}
        <Button size="sm" variant="ghost" onClick={() => onAnswer(false)}>
          Don't allow
        </Button>
      </div>
    </section>
  )
}
