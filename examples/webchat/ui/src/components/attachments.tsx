import { FileTextIcon, XIcon } from "lucide-react"
import { cn } from "cn"

import type { Attached } from "@/lib/transcript"

// Attachments shows files: small and removable in the composer, larger in a sent message.
export function Attachments(props: { files: Attached[]; onRemove?: (index: number) => void; className?: string }) {
  const { files, onRemove, className } = props
  return (
    <ul data-slot="attachments" aria-label="Attached files" className={cn("flex min-w-0 flex-wrap gap-2", className)}>
      {files.map((file, i) => (
        <li key={i} className="relative flex max-w-full min-w-0">
          {file.image ? (
            <img
              src={file.image}
              alt={file.name}
              title={file.name}
              className={cn("rounded-xl border object-cover", onRemove ? "size-16" : "max-h-60 max-w-full")}
            />
          ) : (
            <span
              className={cn(
                "flex min-w-0 items-center gap-2 rounded-xl border bg-card px-3 text-sm font-normal text-foreground",
                onRemove ? "h-16 pr-8" : "h-11"
              )}
            >
              <FileTextIcon className="size-4 shrink-0 text-muted-foreground" />
              <span className="max-w-48 truncate" title={file.name}>
                {file.name}
              </span>
            </span>
          )}
          {onRemove && (
            <button
              type="button"
              aria-label={`Remove ${file.name}`}
              onClick={() => onRemove(i)}
              className="absolute top-1 right-1 flex size-5 cursor-pointer items-center justify-center rounded-full bg-foreground/80 text-background outline-none hover:bg-foreground focus-visible:ring-3 focus-visible:ring-ring/50"
            >
              <XIcon className="size-3" />
            </button>
          )}
        </li>
      ))}
    </ul>
  )
}
